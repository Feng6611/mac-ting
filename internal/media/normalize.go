package media

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
)

const (
	quietRMSDB      = -30
	quietPeakDB     = -6
	silentChannelDB = -45
	stereoGapDB     = 20
)

type audioLevel struct {
	peak, rms float64
}

// plan says how to turn the decoded channels into the 16 kHz mono recording.
type plan struct {
	channel int  // index of the single channel to keep, or -1 to average all
	boost   bool // apply the quiet-audio dynamic gain
}

func measureChannels(ctx context.Context, c *cafPCM) ([]audioLevel, error) {
	squares := make([]float64, c.channels)
	peaks := make([]float64, c.channels)
	err := c.forEachBlock(ctx, func(b []byte, frames int) {
		stride := 4 * c.channels
		for ch := range peaks {
			var sum float64
			peak := peaks[ch]
			for off := 4 * ch; off < len(b); off += stride {
				s := float64(math.Float32frombits(binary.LittleEndian.Uint32(b[off:])))
				sum += s * s
				peak = max(peak, s, -s)
			}
			squares[ch] += sum
			peaks[ch] = peak
		}
	})
	if err != nil {
		return nil, err
	}
	if c.frames == 0 {
		return nil, fmt.Errorf("empty PCM")
	}
	levels := make([]audioLevel, c.channels)
	for ch := range levels {
		levels[ch].peak = 20 * math.Log10(peaks[ch])
		levels[ch].rms = 10 * math.Log10(squares[ch]/float64(c.frames))
	}
	return levels, nil
}

func choosePlan(levels []audioLevel) plan {
	loudest := 0
	for i, level := range levels {
		if level.rms > levels[loudest].rms {
			loudest = i
		}
	}
	level := levels[loudest]
	p := plan{channel: -1}
	if len(levels) == 1 {
		p.channel = 0
	}
	if len(levels) > 2 || (len(levels) == 2 && levels[1-loudest].rms < silentChannelDB &&
		level.rms-levels[1-loudest].rms >= stereoGapDB) {
		p.channel = loudest
	}
	// Low RMS alone can also describe a recording with strong peaks and a lot
	// of quiet audio. Boost only when there is headroom on the selected input.
	peak := level.peak
	if len(levels) == 2 && p.channel < 0 {
		peak = max(peak, levels[1-loudest].peak)
	}
	p.boost = level.rms < quietRMSDB && peak < quietPeakDB && !math.IsInf(level.rms, -1)
	return p
}

// mixdown extracts the mono signal described by p, one block at a time.
func mixdown(ctx context.Context, c *cafPCM, p plan) ([]float32, error) {
	out := make([]float32, 0, c.frames)
	stride := 4 * c.channels
	err := c.forEachBlock(ctx, func(b []byte, frames int) {
		for off := 0; off < len(b); off += stride {
			if p.channel >= 0 {
				out = append(out, math.Float32frombits(binary.LittleEndian.Uint32(b[off+4*p.channel:])))
				continue
			}
			var sum float64
			for ch := 0; ch < c.channels; ch++ {
				sum += float64(math.Float32frombits(binary.LittleEndian.Uint32(b[off+4*ch:])))
			}
			out = append(out, float32(sum/float64(c.channels)))
		}
	})
	return out, err
}
