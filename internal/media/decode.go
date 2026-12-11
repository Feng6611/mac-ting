package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// DecoderPath is the macOS built-in converter. It ships with every macOS
// version the app supports, so nothing has to be installed.
const DecoderPath = "/usr/bin/afconvert"

var (
	errUnreadableAudio = errors.New("无法读取此音频文件，可能已损坏或格式不受支持")
	errUnsupportedExt  = errors.New("暂不支持 mkv、webm、wma 格式，请先转换为 m4a、mp3 或 wav 后再导入")
	errNoAudioTrack    = errors.New("这个文件里没有音轨")
)

// FindDecoder returns the audio converter to use. override is for tests.
func FindDecoder(override string) (string, bool) {
	for _, candidate := range []string{override, DecoderPath} {
		if candidate == "" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, true
		}
	}
	return "", false
}

// decodeToCAF converts any file macOS can open into 16 kHz 32-bit float PCM in a CAF
// container, keeping the source channels. Float avoids an intermediate
// 16-bit rounding (it changed a transcript character in the evaluation), and CAF
// has no 4 GiB limit, so long multichannel recordings stay valid.
func decodeToCAF(ctx context.Context, decoder, src, dst string) error {
	cmd := exec.CommandContext(ctx, decoder, "-f", "caff", "-d", "LEF32@16000",
		"--src-complexity", "bats", "-r", "127", src, dst)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return classifyDecodeFailure(src, err, out.String())
	}
	return nil
}

func classifyDecodeFailure(src string, err error, detail string) error {
	switch strings.ToLower(filepath.Ext(src)) {
	case ".mkv", ".webm", ".wma":
		log.Printf("audio import %q: %v: %s", src, err, strings.TrimSpace(detail))
		return errUnsupportedExt
	case ".mp4", ".mov", ".m4v", ".3gp":
		if strings.Contains(detail, "dta?") && !hasAudioTrack(src) {
			log.Printf("audio import %q: no audio track", src)
			return errNoAudioTrack
		}
	}
	return unreadableAudio(src, err, detail)
}

// hasAudioTrack looks for a 'soun' handler in the movie box. It returns true
// when the structure cannot be read, leaving the generic message to the caller.
func hasAudioTrack(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return true
	}
	for pos := int64(0); pos+8 <= stat.Size(); {
		var h [16]byte
		n, _ := f.ReadAt(h[:], pos)
		if n < 8 {
			return true
		}
		size, hdr := int64(binary.BigEndian.Uint32(h[:4])), int64(8)
		switch size {
		case 1:
			if n < 16 {
				return true
			}
			size, hdr = int64(binary.BigEndian.Uint64(h[8:])), 16
		case 0:
			size = stat.Size() - pos
		}
		if size < hdr {
			return true
		}
		if string(h[4:8]) == "moov" {
			if size-hdr > 64<<20 {
				return true
			}
			body := make([]byte, size-hdr)
			if _, err := f.ReadAt(body, pos+hdr); err != nil && err != io.EOF {
				return true
			}
			video := false
			for rest := body; ; {
				i := bytes.Index(rest, []byte("hdlr"))
				if i < 0 || i+16 > len(rest) {
					break
				}
				switch string(rest[i+12 : i+16]) {
				case "soun":
					return true
				case "vide":
					video = true
				}
				rest = rest[i+4:]
			}
			return !video
		}
		pos += size
	}
	return true
}

func unreadableAudio(source string, err error, detail string) error {
	log.Printf("audio import %q: %v: %s", source, err, strings.TrimSpace(detail))
	return errUnreadableAudio
}

// cafPCM describes the 32-bit float interleaved PCM payload of a CAF file.
type cafPCM struct {
	file     *os.File
	channels int
	rate     int
	offset   int64
	frames   int64
}

func (c *cafPCM) Close() error { return c.file.Close() }

func openCAF(path string) (*cafPCM, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	c, err := parseCAF(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	return c, nil
}

func parseCAF(f *os.File) (*cafPCM, error) {
	stat, err := f.Stat()
	if err != nil {
		return nil, err
	}
	var head [8]byte
	if _, err := f.ReadAt(head[:], 0); err != nil || string(head[:4]) != "caff" {
		return nil, fmt.Errorf("not a CAF file")
	}
	be := binary.BigEndian
	c := &cafPCM{file: f}
	var haveDesc bool
	for pos := int64(8); pos+12 <= stat.Size(); {
		var h [12]byte
		if _, err := f.ReadAt(h[:], pos); err != nil {
			return nil, err
		}
		size := int64(be.Uint64(h[4:]))
		body := pos + 12
		switch string(h[:4]) {
		case "desc":
			var d [32]byte
			if size < 32 {
				return nil, fmt.Errorf("truncated CAF desc")
			}
			if _, err := f.ReadAt(d[:], body); err != nil {
				return nil, err
			}
			rate := math.Float64frombits(be.Uint64(d[:8]))
			flags, bpp, ch, bits := be.Uint32(d[12:]), int(be.Uint32(d[16:])), int(be.Uint32(d[24:])), be.Uint32(d[28:])
			if string(d[8:12]) != "lpcm" || flags&1 == 0 || flags&2 == 0 || bits != 32 || ch == 0 ||
				bpp != 4*ch || be.Uint32(d[20:]) != 1 || rate != 16000 {
				return nil, fmt.Errorf("unexpected CAF format")
			}
			c.channels, c.rate, haveDesc = ch, int(rate), true
		case "data":
			if !haveDesc {
				return nil, fmt.Errorf("CAF data before desc")
			}
			avail := stat.Size() - body - 4
			if size >= 4 && size-4 < avail {
				avail = size - 4
			}
			c.offset = body + 4
			c.frames = avail / int64(4*c.channels)
			return c, nil
		}
		if size < 0 {
			break
		}
		pos = body + size
	}
	return nil, fmt.Errorf("CAF has no audio data")
}

// forEachBlock streams whole frames in blocks of at most maxFrames.
func (c *cafPCM) forEachBlock(ctx context.Context, fn func(b []byte, frames int)) error {
	const blockFrames = 1 << 16
	frameSize := 4 * c.channels
	buf := make([]byte, blockFrames*frameSize)
	r := io.NewSectionReader(c.file, c.offset, c.frames*int64(frameSize))
	for done := int64(0); done < c.frames; {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := int(min(int64(blockFrames), c.frames-done))
		if _, err := io.ReadFull(r, buf[:n*frameSize]); err != nil {
			return err
		}
		fn(buf[:n*frameSize], n)
		done += int64(n)
	}
	return nil
}
