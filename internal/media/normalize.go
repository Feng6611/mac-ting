package media

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

const (
	quietRMSDB      = -30
	quietPeakDB     = -6
	silentChannelDB = -45
	stereoGapDB     = 20
	// The gain ceiling is a multiplier (~24 dB), with a minimum frame level
	// below which the filter does not target a higher loudness.
	quietGainFilter = "aresample=16000,dynaudnorm=f=250:g=11:p=0.9:m=16:r=0.10:t=0.003"
)

var (
	errUnreadableAudio = errors.New("无法读取此音频文件，可能已损坏或格式不受支持")
	channelLevels      = regexp.MustCompile(`(?m)^\[Parsed_astats_\d+ @ [^\n]+\] Peak level dB: ([^\n]+)\n\[Parsed_astats_\d+ @ [^\n]+\] RMS level dB: ([^\n]+)`)
)

type audioLevel struct {
	peak, rms float64
}

func normalizationFilter(ctx context.Context, ffmpeg, source string) (string, error) {
	output, err := runAudioFFmpeg(ctx, ffmpeg, "-loglevel", "info", "-filter_threads", "1", "-i", source, "-vn", "-sn", "-dn",
		"-af", "aresample=16000,astats=measure_perchannel=Peak_level+RMS_level:measure_overall=none",
		"-f", "null", "-")
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", unreadableAudio(source, err, output)
	}
	var levels []audioLevel
	for _, match := range channelLevels.FindAllStringSubmatch(output, -1) {
		peak, peakErr := strconv.ParseFloat(match[1], 64)
		rms, rmsErr := strconv.ParseFloat(match[2], 64)
		if peakErr != nil || rmsErr != nil || math.IsNaN(peak) || math.IsNaN(rms) {
			return "", unreadableAudio(source, fmt.Errorf("invalid channel levels"), output)
		}
		levels = append(levels, audioLevel{peak, rms})
	}
	if len(levels) == 0 {
		return "", unreadableAudio(source, fmt.Errorf("ffmpeg reported no channel statistics"), output)
	}
	return chooseNormalizationFilter(levels), nil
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

func runAudioFFmpeg(ctx context.Context, ffmpeg string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, ffmpeg, append([]string{"-hide_banner", "-nostats", "-nostdin"}, args...)...)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return string(out), err
}

func unreadableAudio(source string, err error, detail string) error {
	log.Printf("audio import %q: %v: %s", source, err, strings.TrimSpace(detail))
	return errUnreadableAudio
}
