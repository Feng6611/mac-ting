//go:build darwin && (arm64 || amd64)

package sherpa

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode"
)

const (
	preRoll       = 225 * sampleRate / 1000
	postRoll      = 150 * sampleRate / 1000
	pauseEarliest = 8 * sampleRate
	softLimit     = 16 * sampleRate
	splitLimit    = 23 * sampleRate
	overlapSide   = sampleRate / 2
	energyWindow  = sampleRate / 5
	energyHop     = sampleRate / 20
)

type audioSegment struct {
	start, end                  int64
	overlapBefore, overlapAfter int64 // Recognition context outside the published interval.
}

func planSegments(ctx context.Context, source *io.SectionReader, speech []audioSegment) ([]audioSegment, error) {
	var planned []audioSegment
	var audio sampleBuffer
	var boundary int64
	for i, segment := range speech {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		start := max(boundary, segment.start-preRoll)
		end := min(source.Size()/2, segment.end+postRoll)
		if i+1 < len(speech) && end > speech[i+1].start-preRoll {
			// Divide a short gap between neighbours, even when VAD spans touch.
			end = min(end, segment.end+(speech[i+1].start-segment.end)/2)
		}
		if end <= start {
			continue
		}
		boundary = end

		var before int64
		for end-start > softLimit {
			// Prefer an earlier, clearly quiet pause to keep ASR chunks short.
			// Leave at least two seconds for a useful final chunk.
			cut, quiet, err := minimumEnergyCut(&audio, source, start+pauseEarliest, min(start+softLimit, end-2*sampleRate))
			if err != nil {
				return nil, err
			}
			if !quiet {
				if end-start <= splitLimit {
					break
				}
				cut, quiet, err = minimumEnergyCut(&audio, source, start+softLimit, min(start+splitLimit, end-2*sampleRate))
				if err != nil {
					return nil, err
				}
			}
			var after int64
			if !quiet {
				after = overlapSide
			}
			planned = append(planned, audioSegment{start, cut, before, after})
			start, before = cut, after
		}
		planned = append(planned, audioSegment{start, end, before, 0})
	}
	return planned, nil
}

func minimumEnergyCut(audio *sampleBuffer, source *io.SectionReader, first, last int64) (int64, bool, error) {
	samples, err := audio.read(source, first-energyWindow/2, last+energyWindow/2)
	if err != nil {
		return 0, false, err
	}
	var total float64
	for _, sample := range samples {
		total += float64(sample * sample)
	}
	best := total
	cut := first
	for offset := 0; offset+energyWindow <= len(samples); offset += energyHop {
		var energy float64
		for _, sample := range samples[offset : offset+energyWindow] {
			energy += float64(sample * sample)
		}
		if energy < best {
			best, cut = energy, first+int64(offset)
		}
	}
	// A trough at a quarter of the search region's typical RMS is quiet
	// enough to cut without decoding a second copy of the boundary.
	return cut, best*float64(len(samples)) <= total*energyWindow/16, nil
}

type sampleBuffer struct {
	pcm     []byte
	samples []float32
}

func (b *sampleBuffer) read(source *io.SectionReader, start, end int64) ([]float32, error) {
	n := int(end - start)
	b.pcm = slices.Grow(b.pcm[:0], 2*n)[:2*n]
	if _, err := source.ReadAt(b.pcm, 2*start); err != nil {
		return nil, fmt.Errorf("%w: WAV 音频数据不完整（%v）", ErrInvalidAudio, err)
	}
	b.samples = slices.Grow(b.samples[:0], n)[:n]
	for i := range b.samples {
		b.samples[i] = float32(int16(binary.LittleEndian.Uint16(b.pcm[2*i:]))) / 32768
	}
	return b.samples, nil
}

func trimRepeatedPrefix(previous, current string) string {
	const maxMatch = 12
	var left, right []rune
	var ends []int
	for _, r := range previous {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			left = append(left, unicode.ToLower(r))
		}
	}
	for i, r := range current {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			right = append(right, unicode.ToLower(r))
			ends = append(ends, i+len(string(r)))
			if len(right) == maxMatch {
				break
			}
		}
	}
	for n := min(len(left), len(right)); n >= 3; n-- {
		if string(left[len(left)-n:]) == string(right[:n]) {
			return strings.TrimLeftFunc(current[ends[n-1]:], func(r rune) bool {
				return unicode.IsSpace(r) || unicode.IsPunct(r)
			})
		}
	}
	return current
}
