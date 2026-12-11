package media

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"math"
	"path/filepath"
	"slices"
	"testing"
)

func TestWAVInfoAndAtomicNormalize(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "source.wav"), filepath.Join(dir, "managed.wav")
	wav := make([]byte, 44+32000)
	copy(wav, "RIFF")
	binary.LittleEndian.PutUint32(wav[4:], uint32(len(wav)-8))
	copy(wav[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(wav[16:], 16)
	binary.LittleEndian.PutUint16(wav[20:], 1)
	binary.LittleEndian.PutUint16(wav[22:], 1)
	binary.LittleEndian.PutUint32(wav[24:], 16000)
	binary.LittleEndian.PutUint32(wav[28:], 32000)
	binary.LittleEndian.PutUint16(wav[32:], 2)
	binary.LittleEndian.PutUint16(wav[34:], 16)
	copy(wav[36:], "data")
	binary.LittleEndian.PutUint32(wav[40:], 32000)
	for i, sample := range []uint16{0, 8192, 49152, 32768} {
		binary.LittleEndian.PutUint16(wav[44+i*8000:], sample)
	}
	if err := os.WriteFile(src, wav, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := ExtractWAVInfo(src, 4)
	if err != nil || info.DurationMs != 1000 || info.SampleRate != 16000 ||
		!slices.Equal(info.Waveform, []float32{0, 0.25, 0.5, 1}) {
		t.Fatalf("unexpected WAV info: %+v, %v", info, err)
	}

	decoder, ok := FindDecoder("")
	if !ok {
		t.Skip("macOS afconvert unavailable")
	}
	info, err = NormalizeToWAV(t.Context(), decoder, src, dst)
	if err != nil || info.DurationMs != 1000 || len(info.Waveform) != WaveformBins {
		t.Fatalf("unexpected normalized info: %+v, %v", info, err)
	}
	saved, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NormalizeToWAV(t.Context(), decoder, src+".missing", dst); !errors.Is(err, errUnreadableAudio) {
		t.Fatalf("expected readable import failure, got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := NormalizeToWAV(ctx, decoder, src, dst); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	after, err := os.ReadFile(dst)
	if err != nil || !slices.Equal(saved, after) {
		t.Fatalf("failed or canceled normalization altered destination: %v", err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 2 {
		t.Fatalf("normalization leaked temp files: %v, %v", files, err)
	}
}

func TestNormalizeUnicodePathAndErrors(t *testing.T) {
	decoder, ok := FindDecoder("")
	if !ok {
		t.Skip("macOS afconvert unavailable")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "访谈 录音 (1).wav")
	if err := os.WriteFile(src, testStereoWAV(16000, 0, 8000), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "输出 目录.wav")
	info, err := NormalizeToWAV(t.Context(), decoder, src, dst)
	if err != nil || info.DurationMs != 1000 {
		t.Fatalf("unexpected info: %+v, %v", info, err)
	}
	for ext, want := range map[string]error{".mkv": errUnsupportedExt, ".webm": errUnsupportedExt, ".wma": errUnsupportedExt, ".m4a": errUnreadableAudio} {
		bad := filepath.Join(dir, "坏 文件"+ext)
		if err := os.WriteFile(bad, []byte("not audio at all"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := NormalizeToWAV(t.Context(), decoder, bad, filepath.Join(dir, "x.wav")); !errors.Is(err, want) {
			t.Errorf("%s: got %v, want %v", ext, err, want)
		}
	}
	// Video-only MP4/MOV with 'vide' handler and no 'soun' handler.
	noAudio := filepath.Join(dir, "无声 视频.mp4")
	moov := make([]byte, 8+16)
	binary.BigEndian.PutUint32(moov[0:], uint32(len(moov)))
	copy(moov[4:], "moov")
	copy(moov[8:], "hdlr\x00\x00\x00\x00\x00\x00\x00\x00vide")
	if err := os.WriteFile(noAudio, moov, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := classifyDecodeFailure(noAudio, errors.New("exit 1"), "dta?"); !errors.Is(err, errNoAudioTrack) {
		t.Errorf("video without audio: got %v, want %v", err, errNoAudioTrack)
	}
	// SweepTemp removes stale .ting-* temp files but keeps normal files.
	staleCAF := filepath.Join(dir, ".ting-stale.tmp.caf")
	staleWAV := filepath.Join(dir, ".ting-stale.tmp.wav")
	keep := filepath.Join(dir, "keep.wav")
	for _, p := range []string{staleCAF, staleWAV, keep} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	SweepTemp(dir)
	for _, p := range []string{staleCAF, staleWAV} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("SweepTemp did not remove %s", p)
		}
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("SweepTemp removed normal file %s: %v", keep, err)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, ".ting-*")); len(files) != 0 {
		t.Fatalf("leaked temp files: %v", files)
	}
}

// testStereoWAV returns a one-second 16 kHz stereo WAV with constant sample
// values on each channel.
func testStereoWAV(rate int, left, right int16) []byte {
	size := rate * 4
	wav := make([]byte, 44+size)
	le := binary.LittleEndian
	copy(wav, "RIFF")
	le.PutUint32(wav[4:], uint32(len(wav)-8))
	copy(wav[8:], "WAVEfmt ")
	le.PutUint32(wav[16:], 16)
	le.PutUint16(wav[20:], 1)
	le.PutUint16(wav[22:], 2)
	le.PutUint32(wav[24:], uint32(rate))
	le.PutUint32(wav[28:], uint32(rate*4))
	le.PutUint16(wav[32:], 4)
	le.PutUint16(wav[34:], 16)
	copy(wav[36:], "data")
	le.PutUint32(wav[40:], uint32(size))
	for i := 0; i < rate; i++ {
		le.PutUint16(wav[44+4*i:], uint16(left))
		le.PutUint16(wav[46+4*i:], uint16(right))
	}
	return wav
}

func TestChoosePlan(t *testing.T) {
	for _, tc := range []struct {
		name   string
		levels []audioLevel
		want   plan
	}{
		{"ordinary mono", []audioLevel{{-4, -22}}, plan{0, false}},
		{"ordinary stereo", []audioLevel{{-8, -24}, {-7, -26}}, plan{-1, false}},
		{"near-silent left", []audioLevel{{-40, -62}, {-8, -25}}, plan{1, false}},
		{"quiet stereo", []audioLevel{{-15, -33}, {-12, -35}}, plan{-1, true}},
		{"quiet array", []audioLevel{{-12, -38}, {-19, -40}, {-10, -37}}, plan{2, true}},
		{"quiet RMS with strong peak", []audioLevel{{-3, -42}}, plan{0, false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := choosePlan(tc.levels); got != tc.want {
				t.Errorf("plan = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestDynamicGain(t *testing.T) {
	// Quiet speech-like burst (peak ~0.02) with a silent gap: the burst is
	// boosted toward the targets, never beyond 12x, and silence is untouched.
	samples := make([]float32, 16000*20)
	for i := range samples {
		if i/4000%4 != 3 {
			samples[i] = float32(150.0 / 32768 * math.Sin(float64(i)*0.05))
		} else {
			samples[i] = 2.0 / 32768
		}
	}
	applyDynamicGain(samples, 16000)
	var peak int
	for _, s := range samples[16000*8 : 16000*9] {
		peak = max(peak, int(math.Abs(float64(s))*32768))
	}
	if peak < 150*3 || peak > 150*12+1 {
		t.Fatalf("unexpected boosted peak %d", peak)
	}
	if math.Abs(float64(samples[3*4000+10]))*32768 > 30 {
		t.Fatalf("silent frame boosted: %v", samples[3*4000+10])
	}
}
