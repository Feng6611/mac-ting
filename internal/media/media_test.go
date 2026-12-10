package media

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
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

	ffmpeg, ok := FindFFmpeg("")
	if !ok {
		t.Skip("ffmpeg unavailable for normalization")
	}
	info, err = NormalizeToWAV(t.Context(), ffmpeg, src, dst)
	if err != nil || info.DurationMs != 1000 || len(info.Waveform) != WaveformBins {
		t.Fatalf("unexpected normalized info: %+v, %v", info, err)
	}
	saved, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NormalizeToWAV(t.Context(), ffmpeg, src+".missing", dst); err == nil {
		t.Fatal("normalization unexpectedly succeeded")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := NormalizeToWAV(ctx, ffmpeg, src, dst); !errors.Is(err, context.Canceled) {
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
