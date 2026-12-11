// Package media normalizes source recordings and extracts playback metadata.
package media

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

const WaveformBins = 200

type Info struct {
	DurationMs int64
	SampleRate int
	Waveform   []float32
}

func FindFFmpeg(override string) (string, bool) {
	for _, candidate := range []string{override, "ffmpeg", "/opt/homebrew/bin/ffmpeg", "/usr/local/bin/ffmpeg"} {
		if candidate == "" {
			continue
		}
		if path, err := exec.LookPath(candidate); err == nil {
			return path, true
		}
	}
	return "", false
}

func NormalizeToWAV(ctx context.Context, ffmpegPath, srcPath, dstPath string) (Info, error) {
	if ffmpegPath == "" {
		return Info{}, fmt.Errorf("找不到 ffmpeg")
	}
	tmp, err := os.CreateTemp(filepath.Dir(dstPath), ".ting-*.tmp.wav")
	if err != nil {
		return Info{}, err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Close(); err != nil {
		return Info{}, err
	}
	filter, err := normalizationFilter(ctx, ffmpegPath, srcPath)
	if err != nil {
		return Info{}, err
	}
	args := []string{"-loglevel", "error", "-y", "-i", srcPath, "-vn", "-sn", "-dn"}
	if filter != "" {
		args = append(args, "-af", filter)
	}
	cmd := audioFFmpegCommand(ctx, ffmpegPath, append(args, "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", tmp.Name())...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return Info{}, ctx.Err()
		}
		return Info{}, unreadableAudio(srcPath, err, string(out))
	}
	info, err := extractWAVInfo(ctx, tmp.Name(), WaveformBins, true)
	if err != nil {
		if ctx.Err() != nil {
			return Info{}, ctx.Err()
		}
		return Info{}, unreadableAudio(srcPath, err, "")
	}
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	if err := os.Rename(tmp.Name(), dstPath); err != nil {
		return Info{}, err
	}
	return info, nil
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
