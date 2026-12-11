//go:build darwin && (arm64 || amd64)

// Package sherpa runs local offline transcription through the sherpa-onnx C API.
package sherpa

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"

	"github.com/ebitengine/purego"
)

const (
	sampleRate    = 16000
	vadWindow     = 512
	vadThreshold  = 0.45
	vadMinSilence = 0.40
	vadMinSpeech  = 0.25
	vadLongSpeech = 35
)

var controlTag = regexp.MustCompile(`<\|[^<>]*\|>`)

// Config selects the installed recognizer, Silero VAD and optional punctuation model.
type Config struct {
	VADModelPath   string
	ASRModelPath   string
	TokensPath     string
	UseITN         bool
	Recognizer     string
	PunctModelPath string
	Threads        int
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
		Recognizer:   "sense-voice",
	}
}

// Recognizer owns the native offline recognizer. Use Open to construct one.
type Recognizer struct {
	mu     sync.Mutex
	api    *nativeAPI
	handle uintptr
	punct  uintptr
	vad    vadModelConfig
}

// Open loads the v2.0.4 C API and creates a CPU recognizer.
func Open(libDir string, cfg Config) (*Recognizer, error) {
	paths := []string{cfg.VADModelPath, cfg.ASRModelPath, cfg.TokensPath}
	if cfg.PunctModelPath != "" {
		paths = append(paths, cfg.PunctModelPath)
	}
	for _, path := range paths {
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
	config := recognizerConfig(cfg)
	r.handle = api.createRecognizer(&config)
	runtime.KeepAlive(&config)
	if r.handle == 0 {
		_ = r.Close()
		return nil, fmt.Errorf("sherpa-onnx could not create the %s recognizer", cfg.Recognizer)
	}

	if cfg.PunctModelPath != "" {
		config := punctuationConfig(cfg)
		r.punct = api.createPunctuation(&config)
		runtime.KeepAlive(&config)
		if r.punct == 0 {
			_ = r.Close()
			return nil, fmt.Errorf("sherpa-onnx could not create the CT-Transformer punctuation processor")
		}
	}

	r.vad = vadModelConfig{
		sileroVad: sileroVadModelConfig{
			model:              cString(cfg.VADModelPath),
			threshold:          vadThreshold,
			minSilenceDuration: vadMinSilence,
			minSpeechDuration:  vadMinSpeech,
			windowSize:         vadWindow,
			maxSpeechDuration:  vadLongSpeech,
		},
		sampleRate: sampleRate,
		numThreads: 1,
		provider:   cString("cpu"),
	}
	return r, nil
}

func (cfg Config) threads() int {
	if cfg.Threads > 0 {
		return cfg.Threads
	}
	return max(1, min(4, runtime.NumCPU()))
}

func recognizerConfig(cfg Config) offlineRecognizerConfig {
	config := offlineRecognizerConfig{
		featConfig: featureConfig{sampleRate: sampleRate, featureDim: 80},
		modelConfig: offlineModelConfig{
			tokens: cString(cfg.TokensPath), numThreads: int32(cfg.threads()), provider: cString("cpu"),
		},
		decodingMethod: cString("greedy_search"),
	}
	if cfg.Recognizer == "paraformer" {
		config.modelConfig.paraformer.model = cString(cfg.ASRModelPath)
	} else {
		config.modelConfig.senseVoice = offlineSenseVoiceModelConfig{
			model: cString(cfg.ASRModelPath), language: cString("auto"),
		}
		if cfg.UseITN {
			config.modelConfig.senseVoice.useItn = 1
		}
	}
	return config
}

func punctuationConfig(cfg Config) offlinePunctuationConfig {
	return offlinePunctuationConfig{
		ctTransformer: cString(cfg.PunctModelPath), numThreads: int32(min(2, cfg.threads())),
		provider: cString("cpu"),
	}
}

// Close releases native resources. It waits for an in-flight transcription.
func (r *Recognizer) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.api == nil {
		return nil
	}
	if r.punct != 0 {
		r.api.destroyPunctuation(r.punct)
		r.punct = 0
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

// TranscribeWAV transcribes 16 kHz mono signed 16-bit PCM WAV audio. Calls on a
// recognizer are serialized. The synchronous callback must not reenter it.
func (r *Recognizer) TranscribeWAV(ctx context.Context, path string, onSegment func(startMs, endMs int64, text string)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, source, err := OpenWAV(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return r.TranscribePCM(ctx, source, onSegment, nil)
}

var ErrInvalidAudio = errors.New("audio_invalid")

// OpenWAV validates a normalized WAV and restricts reads to its PCM data.
func OpenWAV(path string) (*os.File, *io.SectionReader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: 无法打开 WAV：%s（%v）", ErrInvalidAudio, path, err)
	}
	source, err := wavPCM(f)
	if err != nil {
		f.Close()
		return nil, nil, fmt.Errorf("%w: 无法读取 WAV：%s（%v）", ErrInvalidAudio, path, err)
	}
	return f, source, nil
}

// TranscribePCM accepts a PCM reader returned by OpenWAV. Callbacks run
// synchronously and must not reenter the recognizer.
func (r *Recognizer) TranscribePCM(ctx context.Context, source *io.SectionReader, onSegment func(int64, int64, string), onProgress func(int, int)) error {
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
	segments, err := r.speechSegments(ctx, source)
	if err != nil {
		return err
	}
	var previousText string
	var audio sampleBuffer
	for i, segment := range segments {
		if err := ctx.Err(); err != nil {
			return err
		}
		samples, err := audio.read(source, segment.start-segment.overlapBefore, segment.end+segment.overlapAfter)
		if err != nil {
			return err
		}
		text, err := r.decode(samples)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if segment.overlapBefore != 0 {
			text = trimRepeatedPrefix(previousText, text)
		}
		previousText = text
		if text != "" {
			onSegment(segment.start*1000/sampleRate, segment.end*1000/sampleRate, text)
		}
		if onProgress != nil {
			onProgress(i+1, len(segments))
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
	text := cleanText(copyCString(result.text))
	if text != "" && r.punct != 0 {
		input := cString(text)
		punctuated := a.addPunctuation(r.punct, input)
		runtime.KeepAlive(input)
		if punctuated == nil {
			return "", fmt.Errorf("sherpa-onnx returned no punctuation result")
		}
		defer a.freePunctuationText(punctuated)
		text = cleanText(copyCString(punctuated))
	}
	return text, nil
}

func (a *nativeAPI) drainVAD(vad uintptr, frames int64, segments *[]audioSegment) error {
	for a.emptyVAD(vad) == 0 {
		segment := a.frontVAD(vad)
		if segment == nil {
			return fmt.Errorf("sherpa-onnx VAD returned no segment")
		}
		start := segment.start
		end := min(start+int64(segment.n), frames)
		if start < 0 || segment.n < 0 || (end > start && segment.samples == nil) {
			a.destroySegment(segment)
			return fmt.Errorf("sherpa-onnx VAD returned invalid segment data")
		}
		if end > start {
			if i := len(*segments) - 1; i >= 0 && (*segments)[i].end == start {
				(*segments)[i].end = end
			} else {
				*segments = append(*segments, audioSegment{start: start, end: end})
			}
		}
		a.destroySegment(segment)
		a.popVAD(vad)
	}
	return nil
}

func cleanText(s string) string { return strings.TrimSpace(controlTag.ReplaceAllString(s, "")) }
