// Package media normalizes source recordings and extracts playback metadata.
package media

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
)

const WaveformBins = 200

type Info struct {
	DurationMs int64
	SampleRate int
	Waveform   []float32
}

// NormalizeToWAV decodes srcPath with the macOS converter and writes a managed
// 16 kHz mono 16-bit PCM WAV to dstPath. Temporary files live next to dstPath
// and are always removed.
func NormalizeToWAV(ctx context.Context, decoder, srcPath, dstPath string) (Info, error) {
	if decoder == "" {
		return Info{}, fmt.Errorf("找不到系统音频转换工具")
	}
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	dir := filepath.Dir(dstPath)
	caf, err := tempName(dir, ".ting-*.tmp.caf")
	if err != nil {
		return Info{}, err
	}
	defer os.Remove(caf)
	if err := decodeToCAF(ctx, decoder, srcPath, caf); err != nil {
		return Info{}, err
	}
	pcm, err := openCAF(caf)
	if err != nil {
		return Info{}, unreadableAudio(srcPath, err, "")
	}
	defer pcm.Close()
	levels, err := measureChannels(ctx, pcm)
	if err == nil {
		var samples []float32
		p := choosePlan(levels)
		if samples, err = mixdown(ctx, pcm, p); err == nil {
			if p.boost {
				applyDynamicGain(samples, pcm.rate)
			}
			var tmp string
			if tmp, err = tempName(dir, ".ting-*.tmp.wav"); err == nil {
				defer os.Remove(tmp)
				if err = writeWAVFile(tmp, samples, pcm.rate); err == nil {
					var info Info
					if info, err = extractWAVInfo(ctx, tmp, WaveformBins, true); err == nil {
						if err = ctx.Err(); err == nil {
							if err = os.Rename(tmp, dstPath); err == nil {
								return info, nil
							}
							return Info{}, err
						}
					}
				}
			}
		}
	}
	if ctx.Err() != nil {
		return Info{}, ctx.Err()
	}
	return Info{}, unreadableAudio(srcPath, err, "")
}

// SweepTemp removes leftovers of interrupted imports from dir.
func SweepTemp(dir string) {
	for _, pattern := range []string{".ting-*.tmp.caf", ".ting-*.tmp.wav"} {
		old, _ := filepath.Glob(filepath.Join(dir, pattern))
		for _, name := range old {
			_ = os.Remove(name)
		}
	}
}

func tempName(dir, pattern string) (string, error) {
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	name := f.Name()
	return name, f.Close()
}

func writeWAVFile(path string, samples []float32, rate int) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	size := len(samples) * 2
	var h [44]byte
	le := binary.LittleEndian
	copy(h[:], "RIFF")
	le.PutUint32(h[4:], uint32(36+size))
	copy(h[8:], "WAVEfmt ")
	le.PutUint32(h[16:], 16)
	le.PutUint16(h[20:], 1)
	le.PutUint16(h[22:], 1)
	le.PutUint32(h[24:], uint32(rate))
	le.PutUint32(h[28:], uint32(rate*2))
	le.PutUint16(h[32:], 2)
	le.PutUint16(h[34:], 16)
	copy(h[36:], "data")
	le.PutUint32(h[40:], uint32(size))
	w := bufio.NewWriterSize(f, 1<<20)
	w.Write(h[:])
	buf := make([]byte, 2)
	for _, s := range samples {
		v := math.Round(float64(s) * 32768)
		le.PutUint16(buf, uint16(int16(max(-32768, min(32767, v)))))
		w.Write(buf)
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func ExtractWAVInfo(path string, bins int) (Info, error) {
	return extractWAVInfo(context.Background(), path, bins, false)
}

func extractWAVInfo(ctx context.Context, path string, bins int, normalized bool) (Info, error) {
	if bins < 0 {
		return Info{}, fmt.Errorf("invalid waveform bin count: %d", bins)
	}
	f, err := os.Open(path)
	if err != nil {
		return Info{}, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return Info{}, err
	}
	var header [12]byte
	if _, err := io.ReadFull(f, header[:]); err != nil {
		return Info{}, err
	}
	if string(header[:4]) != "RIFF" || string(header[8:]) != "WAVE" {
		return Info{}, fmt.Errorf("invalid RIFF/WAVE header")
	}
	end := int64(binary.LittleEndian.Uint32(header[4:8])) + 8
	if end > stat.Size() || end < 12 {
		return Info{}, fmt.Errorf("invalid RIFF size")
	}
	var rate, channels int
	var dataOffset, dataSize int64
	for pos := int64(12); pos+8 <= end; {
		var chunk [8]byte
		if _, err := f.ReadAt(chunk[:], pos); err != nil {
			return Info{}, err
		}
		size := int64(binary.LittleEndian.Uint32(chunk[4:]))
		offset := pos + 8
		pos = offset + size + size%2
		if pos > end {
			return Info{}, fmt.Errorf("truncated WAV chunk %q", chunk[:4])
		}
		switch string(chunk[:4]) {
		case "fmt ":
			var format [16]byte
			if size < int64(len(format)) {
				return Info{}, fmt.Errorf("truncated WAV format chunk")
			}
			if _, err := f.ReadAt(format[:], offset); err != nil {
				return Info{}, err
			}
			rate = int(binary.LittleEndian.Uint32(format[4:]))
			channels = int(binary.LittleEndian.Uint16(format[2:]))
			if binary.LittleEndian.Uint16(format[:]) != 1 || binary.LittleEndian.Uint16(format[14:]) != 16 ||
				rate <= 0 || channels == 0 || int(binary.LittleEndian.Uint16(format[12:])) != channels*2 {
				return Info{}, fmt.Errorf("expected 16-bit PCM WAV")
			}
		case "data":
			if dataOffset == 0 {
				dataOffset, dataSize = offset, size
			}
		}
		if rate != 0 && dataOffset != 0 {
			break
		}
	}
	if rate == 0 || dataOffset == 0 || dataSize%int64(channels*2) != 0 {
		return Info{}, fmt.Errorf("missing or invalid WAV audio data")
	}
	if normalized && (rate != 16000 || channels != 1 || dataSize == 0) {
		return Info{}, fmt.Errorf("expected nonempty 16 kHz mono WAV")
	}
	frameSize := channels * 2
	frames := dataSize / int64(frameSize)
	info := Info{DurationMs: frames * 1000 / int64(rate), SampleRate: rate, Waveform: make([]float32, bins)}
	if frames == 0 || bins == 0 {
		return info, nil
	}
	// Use whole frames per chunk so a multi-channel frame stays in one bin.
	buf := make([]byte, max(1, 64*1024/frameSize)*frameSize)
	input := io.NewSectionReader(f, dataOffset, dataSize)
	for frame := int64(0); frame < frames; {
		if err := ctx.Err(); err != nil {
			return Info{}, err
		}
		remaining := min(int64(len(buf)), (frames-frame)*int64(frameSize))
		if _, err := io.ReadFull(input, buf[:remaining]); err != nil {
			return Info{}, err
		}
		for offset := 0; offset < int(remaining); offset += frameSize {
			peak := 0
			for channel := 0; channel < frameSize; channel += 2 {
				sample := int(int16(binary.LittleEndian.Uint16(buf[offset+channel:])))
				peak = max(peak, sample, -sample)
			}
			bin := frame * int64(bins) / frames
			info.Waveform[bin] = max(info.Waveform[bin], float32(peak)/32768)
			frame++
		}
	}
	return info, nil
}
