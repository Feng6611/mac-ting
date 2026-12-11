//go:build darwin && (arm64 || amd64)

// Package sherpa runs local SenseVoice transcription through the sherpa-onnx C API.
package sherpa

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	sampleRate       = 16000
	vadWindow        = 512
	maxSpeechSeconds = 25
)

var controlTag = regexp.MustCompile(`<\|[^<>]*\|>`)

// Config selects the installed Silero and SenseVoice model files.
type Config struct {
	VADModelPath string
	ASRModelPath string
	TokensPath   string
	UseITN       bool
}

// SenseVoiceConfig uses the same installed paths as the sensevoice-small-int8
// entry in workers/models.json.
func SenseVoiceConfig(modelsDir string) Config {
	modelDir := filepath.Join(modelsDir, "sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2024-07-17")
	return Config{
		VADModelPath: filepath.Join(modelsDir, "silero-vad", "silero_vad.onnx"),
		ASRModelPath: filepath.Join(modelDir, "model.int8.onnx"),
		TokensPath:   filepath.Join(modelDir, "tokens.txt"),
		UseITN:       true,
	}
}

// Recognizer owns the native offline recognizer. Use Open to construct one.
type Recognizer struct {
	mu     sync.Mutex
	api    *nativeAPI
	handle uintptr
	vad    vadModelConfig
}

// Open loads the v2.0.4 C API and creates a CPU SenseVoice recognizer.
func Open(libDir string, cfg Config) (*Recognizer, error) {
	for _, path := range []string{cfg.VADModelPath, cfg.ASRModelPath, cfg.TokensPath} {
		if strings.ContainsRune(path, 0) {
			return nil, fmt.Errorf("model path contains a NUL byte: %q", path)
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("check model file: %w", err)
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, fmt.Errorf("expected a nonempty model file: %s", path)
		}
	}

	api, err := loadAPI(libDir)
	if err != nil {
		return nil, err
	}
	r := &Recognizer{api: api}
	config := offlineRecognizerConfig{
		featConfig: featureConfig{sampleRate: sampleRate, featureDim: 80},
		modelConfig: offlineModelConfig{
			tokens:     cString(cfg.TokensPath),
			numThreads: int32(max(1, min(4, runtime.NumCPU()))),
			provider:   cString("cpu"),
			senseVoice: offlineSenseVoiceModelConfig{
				model:    cString(cfg.ASRModelPath),
				language: cString("auto"),
			},
		},
		decodingMethod: cString("greedy_search"),
	}
	if cfg.UseITN {
		config.modelConfig.senseVoice.useItn = 1
	}
	r.handle = api.createRecognizer(&config)
	runtime.KeepAlive(&config)
	if r.handle == 0 {
		_ = r.Close()
		return nil, fmt.Errorf("sherpa-onnx could not create the SenseVoice recognizer")
	}

	r.vad = vadModelConfig{
		sileroVad: sileroVadModelConfig{
			model:              cString(cfg.VADModelPath),
			threshold:          0.5,
			minSilenceDuration: 0.45,
			minSpeechDuration:  0.25,
			windowSize:         vadWindow,
			maxSpeechDuration:  maxSpeechSeconds,
		},
		sampleRate: sampleRate,
		numThreads: 1,
		provider:   cString("cpu"),
	}
	return r, nil
}

// Close releases native resources. It waits for an in-flight transcription.
func (r *Recognizer) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.api == nil {
		return nil
	}
	if r.handle != 0 {
		r.api.destroyRecognizer(r.handle)
		r.handle = 0
	}
	err := purego.Dlclose(r.api.library)
	r.api = nil
	r.vad = vadModelConfig{}
	return err
}

type audioSegment struct {
	start   int64
	samples []float32
}

// TranscribeWAV transcribes 16 kHz mono signed 16-bit PCM WAV audio. Calls on a
// recognizer are serialized. The synchronous callback must not reenter it.
func (r *Recognizer) TranscribeWAV(ctx context.Context, path string, onSegment func(startMs, endMs int64, text string)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.api == nil {
		return fmt.Errorf("sherpa recognizer is closed")
	}
	if onSegment == nil {
		return fmt.Errorf("segment callback is required")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	source, err := wavPCM(f)
	if err != nil {
		return fmt.Errorf("read WAV %s: %w", path, err)
	}
	segments, err := r.speechSegments(ctx, source)
	if err != nil {
		return err
	}
	for _, segment := range segments {
		if err := ctx.Err(); err != nil {
			return err
		}
		text, err := r.decode(segment.samples)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if text != "" {
			onSegment(segment.start*1000/sampleRate, (segment.start+int64(len(segment.samples)))*1000/sampleRate, text)
		}
	}
	return ctx.Err()
}

func (r *Recognizer) decode(samples []float32) (string, error) {
	a := r.api
	stream := a.createStream(r.handle)
	if stream == 0 {
		return "", fmt.Errorf("sherpa-onnx could not create an offline stream")
	}
	defer a.destroyStream(stream)
	a.acceptOffline(stream, sampleRate, &samples[0], int32(len(samples)))
	runtime.KeepAlive(samples)
	a.decodeOffline(r.handle, stream)
	result := a.getResult(stream)
	if result == nil {
		return "", fmt.Errorf("sherpa-onnx returned no offline result")
	}
	defer a.destroyResult(result)
	return strings.TrimSpace(controlTag.ReplaceAllString(copyCString(result.text), "")), nil
}

func (a *nativeAPI) drainVAD(vad uintptr, frames int64, segments *[]audioSegment) error {
	const limit = maxSpeechSeconds * sampleRate
	for a.emptyVAD(vad) == 0 {
		segment := a.frontVAD(vad)
		if segment == nil {
			return fmt.Errorf("sherpa-onnx VAD returned no segment")
		}
		start := segment.start
		n := min(int64(segment.n), frames-start)
		if start < 0 || segment.n < 0 || (n > 0 && segment.samples == nil) {
			a.destroySegment(segment)
			return fmt.Errorf("sherpa-onnx VAD returned invalid segment data")
		}
		if n > 0 {
			// Copy before releasing the C snapshot and trim final-window padding.
			samples := append([]float32(nil), unsafe.Slice(segment.samples, n)...)
			for offset := 0; offset < len(samples); offset += limit {
				*segments = append(*segments, audioSegment{
					start:   start + int64(offset),
					samples: samples[offset:min(offset+limit, len(samples))],
				})
			}
		}
		a.destroySegment(segment)
		a.popVAD(vad)
	}
	return nil
}
