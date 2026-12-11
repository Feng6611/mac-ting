package sherpa

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestWAVFormat(t *testing.T) {
	for _, tc := range []struct {
		name     string
		channels uint16
		rate     uint32
		valid    bool
	}{
		{"mono 16kHz", 1, 16000, true},
		{"stereo", 2, 16000, false},
		{"44.1kHz", 1, 44100, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const samples = 5
			header := make([]byte, 44+samples*2)
			copy(header, "RIFF")
			le := binary.LittleEndian
			le.PutUint32(header[4:], uint32(len(header)-8))
			copy(header[8:], "WAVEfmt ")
			le.PutUint32(header[16:], 16)
			le.PutUint16(header[20:], 1)
			le.PutUint16(header[22:], tc.channels)
			le.PutUint32(header[24:], tc.rate)
			le.PutUint16(header[32:], 2*tc.channels)
			le.PutUint16(header[34:], 16)
			copy(header[36:], "data")
			le.PutUint32(header[40:], samples*2)
			name := filepath.Join(t.TempDir(), "audio.wav")
			if err := os.WriteFile(name, header, 0o600); err != nil {
				t.Fatal(err)
			}
			f, pcm, err := OpenWAV(name)
			if !tc.valid {
				if err == nil {
					f.Close()
					t.Fatal("accepted invalid WAV")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if pcm.Size() != samples*2 {
				t.Fatalf("PCM size %d", pcm.Size())
			}
		})
	}
}

func TestVADSegments(t *testing.T) {
	const limit = splitLimit
	for _, tc := range []struct {
		name       string
		frames     int
		sample     int16
		vadSamples int32
		lengths    []int
		starts     []int64
	}{
		{"short fallback", 600, 8, 0, []int{600}, []int64{0}},
		{"silence", 600, 0, 0, nil, nil},
		{"long fallback disabled", 31 * sampleRate, 8, 0, nil, nil},
		{"trim and split", limit + 1, 200, limit + vadWindow, []int{softLimit, limit + 1 - softLimit}, []int64{0, softLimit}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := make([]byte, tc.frames*2)
			for i := 0; i < len(data); i += 2 {
				binary.LittleEndian.PutUint16(data[i:], uint16(tc.sample))
			}
			windows, popped := 0, 0
			flushed := false
			samples := make([]float32, tc.vadSamples)
			r := &Recognizer{api: &nativeAPI{
				createVAD: func(_ *vadModelConfig, seconds float32) uintptr {
					if seconds != 120 {
						t.Errorf("buffer seconds %v", seconds)
					}
					return 1
				},
				destroyVAD: func(uintptr) {},
				acceptVAD: func(_ uintptr, p *float32, n int32) {
					windows++
					if n != vadWindow {
						t.Errorf("VAD window %d", n)
					}
					if windows == 1 && *p != float32(tc.sample)/32768 {
						t.Errorf("PCM normalization: %v", *p)
					}
				},
				flushVAD: func(uintptr) { flushed = true },
				emptyVAD: func(uintptr) int32 {
					if flushed && tc.vadSamples != 0 && popped == 0 {
						return 0
					}
					return 1
				},
				frontVAD:       func(uintptr) *speechSegment { return &speechSegment{samples: &samples[0], n: tc.vadSamples} },
				destroySegment: func(*speechSegment) {},
				popVAD:         func(uintptr) { popped++ },
			}}
			segments, err := r.speechSegments(t.Context(), io.NewSectionReader(bytes.NewReader(data), 0, int64(len(data))))
			if err != nil {
				t.Fatal(err)
			}
			var lengths []int
			for i, segment := range segments {
				if i >= len(tc.starts) || segment.start != tc.starts[i] {
					t.Errorf("start %+v", segment.start)
				}
				lengths = append(lengths, int(segment.end-segment.start))
			}
			if !reflect.DeepEqual(lengths, tc.lengths) || !flushed || windows != (tc.frames+vadWindow-1)/vadWindow {
				t.Fatalf("spans %v, flushed %v, windows %d", lengths, flushed, windows)
			}
		})
	}
}
