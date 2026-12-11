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
	"os/exec"
	"strings"
)

const (
	quietRMSDB      = -30
	quietPeakDB     = -6
	silentChannelDB = -45
	stereoGapDB     = 20
	// The gain ceiling is a multiplier (~22 dB), with a minimum frame level
	// below which the filter does not target a higher loudness.
	quietGainFilter = "aresample=16000,dynaudnorm=f=250:g=11:p=0.9:m=12:r=0.018:t=0.003"
)

var errUnreadableAudio = errors.New("无法读取此音频文件，可能已损坏或格式不受支持")

type audioLevel struct {
	peak, rms float64
}

func normalizationFilter(ctx context.Context, ffmpeg, source string) (string, error) {
	// Stream a PCM WAV so FFmpeg supplies the channel count and Go can measure
	// all channels as they decode, without a temporary multichannel file.
	cmd := audioFFmpegCommand(ctx, ffmpeg, "-loglevel", "error", "-i", source,
		"-vn", "-sn", "-dn", "-ar", "16000", "-c:a", "pcm_s16le", "-f", "wav", "pipe:1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", unreadableAudio(source, err, stderr.String())
	}
	levels, readErr := measureChannels(pipe)
	if readErr != nil {
		// Stop reading on an invalid header so FFmpeg can exit before Wait.
		_ = pipe.Close()
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err := errors.Join(readErr, waitErr); err != nil {
		return "", unreadableAudio(source, err, stderr.String())
	}
	return chooseNormalizationFilter(levels), nil
}

func measureChannels(wav io.Reader) ([]audioLevel, error) {
	channels, err := streamWAVChannels(wav)
	if err != nil {
		return nil, err
	}
	frameSize := 2 * channels
	buf := make([]byte, (128*1024/frameSize)*frameSize)
	squares := make([]float64, channels)
	peaks := make([]int, channels)
	var frames int64
	for {
		n, err := io.ReadFull(wav, buf)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return nil, err
		}
		if n%frameSize != 0 {
			return nil, fmt.Errorf("incomplete PCM probe frame")
		}
		for ch, peak := range peaks {
			var sum int64
			for offset := 2 * ch; offset < n; offset += frameSize {
				sample := int(int16(binary.LittleEndian.Uint16(buf[offset:])))
				sum += int64(sample * sample)
				peak = max(peak, sample, -sample)
			}
			squares[ch] += float64(sum)
			peaks[ch] = peak
		}
		frames += int64(n / frameSize)
		if err != nil {
			break
		}
	}
	if frames == 0 {
		return nil, fmt.Errorf("empty PCM probe")
	}
	levels := make([]audioLevel, channels)
	for ch := range channels {
		levels[ch].peak = 20 * math.Log10(float64(peaks[ch])/32768)
		levels[ch].rms = 10 * math.Log10(squares[ch]/float64(frames)/(32768*32768))
	}
	return levels, nil
}

// The FFmpeg pipe uses unknown RIFF and data lengths. Only the format and
// channel count are needed to read complete PCM frames until EOF.
func streamWAVChannels(wav io.Reader) (int, error) {
	var header [12]byte
	if _, err := io.ReadFull(wav, header[:]); err != nil {
		return 0, err
	}
	if string(header[:4]) != "RIFF" || string(header[8:]) != "WAVE" {
		return 0, fmt.Errorf("expected a RIFF/WAVE probe")
	}
	var channels int
	le := binary.LittleEndian
	for {
		var chunk [8]byte
		if _, err := io.ReadFull(wav, chunk[:]); err != nil {
			return 0, err
		}
		size := int64(le.Uint32(chunk[4:]))
		switch string(chunk[:4]) {
		case "fmt ":
			var format [16]byte
			if size < int64(len(format)) {
				return 0, fmt.Errorf("truncated WAV probe format")
			}
			if _, err := io.ReadFull(wav, format[:]); err != nil {
				return 0, err
			}
			size -= int64(len(format))
			channels = int(le.Uint16(format[2:]))
			codec := le.Uint16(format[:])
			if (codec != 1 && codec != 0xfffe) || channels == 0 || int(le.Uint16(format[12:])) != channels*2 ||
				le.Uint16(format[14:]) != 16 {
				return 0, fmt.Errorf("expected 16-bit PCM probe")
			}
		case "data":
			if channels == 0 {
				return 0, fmt.Errorf("WAV probe is missing channel information")
			}
			return channels, nil
		}
		if _, err := io.CopyN(io.Discard, wav, size+size%2); err != nil {
			return 0, err
		}
	}
}

func chooseNormalizationFilter(levels []audioLevel) string {
	loudest := 0
	for i, level := range levels {
		if level.rms > levels[loudest].rms {
			loudest = i
		}
	}
	level := levels[loudest]
	var filters []string
	if len(levels) > 2 || (len(levels) == 2 && levels[1-loudest].rms < silentChannelDB &&
		level.rms-levels[1-loudest].rms >= stereoGapDB) {
		filters = append(filters, fmt.Sprintf("pan=mono|c0=c%d", loudest))
	}
	// Low RMS alone can also describe a recording with strong peaks and a lot
	// of quiet audio. Boost only when there is headroom on the selected input.
	peak := level.peak
	if len(levels) == 2 && len(filters) == 0 {
		peak = max(peak, levels[1-loudest].peak)
	}
	if level.rms < quietRMSDB && peak < quietPeakDB && !math.IsInf(level.rms, -1) {
		if len(levels) == 2 && len(filters) == 0 {
			filters = append(filters, "aformat=channel_layouts=mono")
		}
		filters = append(filters, quietGainFilter)
	}
	return strings.Join(filters, ",")
}

func audioFFmpegCommand(ctx context.Context, ffmpeg string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, ffmpeg, append([]string{"-hide_banner", "-nostats", "-nostdin"}, args...)...)
}

func unreadableAudio(source string, err error, detail string) error {
	log.Printf("audio import %q: %v: %s", source, err, strings.TrimSpace(detail))
	return errUnreadableAudio
}
