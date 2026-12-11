//go:build darwin && (arm64 || amd64)

package sherpa

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
	"unsafe"
)

func TestTranscribeSenseVoice(t *testing.T) {
	libDir := os.Getenv("TING_SHERPA_LIB")
	if libDir == "" {
		t.Skip("set TING_SHERPA_LIB to the sherpa-onnx v2.0.4 dylib directory")
	}
	modelsDir := os.Getenv("TING_SHERPA_MODELS_DIR")
	if modelsDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			t.Fatal(err)
		}
		modelsDir = filepath.Join(home, "Library", "Application Support", "Ting", "models")
	}
	r, err := Open(libDir, SenseVoiceConfig(modelsDir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})

	var transcript strings.Builder
	err = r.TranscribeWAV(t.Context(), "/private/tmp/ting-sherpa/cases/c1.wav", func(startMs, endMs int64, text string) {
		if startMs < 0 || endMs <= startMs {
			t.Errorf("invalid segment times: %d–%d ms", startMs, endMs)
		}
		transcript.WriteString(text)
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.IndexFunc(transcript.String(), func(r rune) bool { return unicode.Is(unicode.Han, r) }) < 0 {
		t.Fatalf("expected Chinese text, got %q", transcript.String())
	}
}

func TestRecognizerAndPunctuationConfig(t *testing.T) {
	input := Config{Recognizer: "paraformer", ASRModelPath: "model.onnx", TokensPath: "tokens.txt",
		PunctModelPath: "punct.onnx", Threads: 3}
	cfg := recognizerConfig(input)
	if copyCString(cfg.modelConfig.paraformer.model) != input.ASRModelPath ||
		copyCString(cfg.modelConfig.tokens) != input.TokensPath || cfg.modelConfig.numThreads != 3 ||
		copyCString(cfg.modelConfig.provider) != "cpu" || cfg.modelConfig.senseVoice.model != nil {
		t.Fatalf("unexpected Paraformer configuration: %+v", cfg.modelConfig)
	}
	punct := punctuationConfig(input)
	if copyCString(punct.ctTransformer) != input.PunctModelPath || punct.numThreads != 2 ||
		copyCString(punct.provider) != "cpu" || unsafe.Sizeof(punct) != 24 || unsafe.Offsetof(punct.provider) != 16 {
		t.Fatalf("unexpected punctuation configuration: %+v", punct)
	}
	if got := cleanText(" <|zh|><|NEUTRAL|><|Speech|><|withitn|>你好世界。\n"); got != "你好世界。" {
		t.Fatalf("unexpected cleaned text %q", got)
	}
}
