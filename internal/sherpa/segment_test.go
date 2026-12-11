package sherpa

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"
)

func TestPlanSegments(t *testing.T) {
	const frames = 30 * sampleRate
	for _, pause := range []int{0, 12, 20} {
		pcm := make([]byte, frames*2)
		for i := range frames {
			if pause != 0 && i >= pause*sampleRate-energyWindow/2 && i < pause*sampleRate+energyWindow/2 {
				continue
			}
			binary.LittleEndian.PutUint16(pcm[2*i:], 1000)
		}
		source := io.NewSectionReader(bytes.NewReader(pcm), 0, int64(len(pcm)))
		segments, err := planSegments(t.Context(), source, []audioSegment{{start: 1000, end: frames}})
		if err != nil || len(segments) != 2 {
			t.Fatalf("segments = %+v, err = %v", segments, err)
		}
		left, right := segments[0], segments[1]
		if left.start != 0 || left.end != right.start || right.end != frames {
			t.Fatalf("invalid split timestamps: %+v", segments)
		}
		if pause != 0 {
			if left.end != int64(pause*sampleRate) || left.overlapAfter != 0 || right.overlapBefore != 0 {
				t.Fatalf("expected a cut at the pause: %+v", segments)
			}
		} else if left.overlapAfter != overlapSide || right.overlapBefore != overlapSide {
			t.Fatalf("expected recognition overlap: %+v", segments)
		}
	}
}

func TestPaddingSharesSmallGap(t *testing.T) {
	source := io.NewSectionReader(bytes.NewReader(nil), 0, 12*sampleRate)
	speech := []audioSegment{{start: sampleRate, end: 2 * sampleRate}, {start: 2*sampleRate + 800, end: 3 * sampleRate}}
	segments, err := planSegments(t.Context(), source, speech)
	if err != nil || len(segments) != 2 ||
		segments[0].start != sampleRate-preRoll || segments[0].end != 2*sampleRate+400 ||
		segments[1].start != segments[0].end || segments[1].end != 3*sampleRate+postRoll {
		t.Fatalf("segments = %+v, err = %v", segments, err)
	}
}

func TestTrimRepeatedPrefix(t *testing.T) {
	if got := trimRepeatedPrefix("请看，调研报告。", "调研报告，已经做好了。"); got != "已经做好了。" {
		t.Errorf("overlap was not removed: %q", got)
	}
	if got := trimRepeatedPrefix("可以。", "可以继续。"); got != "可以继续。" {
		t.Errorf("short repetition was removed: %q", got)
	}
}
