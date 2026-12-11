//go:build darwin && (arm64 || amd64)

package sherpa

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/ebitengine/purego"
)

const abiVersion = "2.0.4"

var ErrUnavailable = errors.New("sherpa-onnx unavailable")

// LibraryDir resolves the libraries beside the bundled helper, or in a dev override.
func LibraryDir() (string, error) {
	if dir := os.Getenv("TING_SHERPA_LIB"); dir != "" {
		return dir, nil
	}
	exe, err := os.Executable()
	return filepath.Dir(exe), err
}

func Probe(libDir string) (string, error) {
	api, err := loadAPI(libDir)
	if err != nil {
		return "", err
	}
	return abiVersion, purego.Dlclose(api.library)
}

type nativeAPI struct {
	library uintptr

	createPunctuation   func(*offlinePunctuationConfig) uintptr
	destroyPunctuation  func(uintptr)
	addPunctuation      func(uintptr, *byte) *byte
	freePunctuationText func(*byte)

	createRecognizer  func(*offlineRecognizerConfig) uintptr
	destroyRecognizer func(uintptr)
	createStream      func(uintptr) uintptr
	destroyStream     func(uintptr)
	acceptOffline     func(uintptr, int32, *float32, int32)
	decodeOffline     func(uintptr, uintptr)
	getResult         func(uintptr) *offlineRecognizerResult
	destroyResult     func(*offlineRecognizerResult)

	createVAD      func(*vadModelConfig, float32) uintptr
	destroyVAD     func(uintptr)
	acceptVAD      func(uintptr, *float32, int32)
	emptyVAD       func(uintptr) int32
	frontVAD       func(uintptr) *speechSegment
	popVAD         func(uintptr)
	flushVAD       func(uintptr)
	destroySegment func(*speechSegment)
}

func loadAPI(libDir string) (api *nativeAPI, err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
	}()
	path, err := filepath.Abs(filepath.Join(libDir, "libsherpa-onnx-c-api.dylib"))
	if err != nil {
		return nil, err
	}
	// The v2.0.4 release resolves @rpath/libonnxruntime.dylib via @loader_path.
	handle, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", path, err)
	}
	api = &nativeAPI{library: handle}
	if err := api.bind(); err != nil {
		_ = purego.Dlclose(handle)
		return nil, err
	}
	return api, nil
}

func (a *nativeAPI) bind() error {
	var version func() string
	const versionSymbol = "SherpaOnnxGetVersionStr"
	if _, err := purego.Dlsym(a.library, versionSymbol); err != nil {
		return fmt.Errorf("resolve %s: %w", versionSymbol, err)
	}
	purego.RegisterLibFunc(&version, a.library, versionSymbol)
	if got := version(); got != abiVersion {
		return fmt.Errorf("sherpa-onnx version %q, need %s for this C ABI", got, abiVersion)
	}

	for _, symbol := range []struct {
		name string
		fn   any
	}{
		{"CreateOfflineRecognizer", &a.createRecognizer},
		{"DestroyOfflineRecognizer", &a.destroyRecognizer},
		{"CreateOfflineStream", &a.createStream},
		{"DestroyOfflineStream", &a.destroyStream},
		{"AcceptWaveformOffline", &a.acceptOffline},
		{"DecodeOfflineStream", &a.decodeOffline},
		{"GetOfflineStreamResult", &a.getResult},
		{"DestroyOfflineRecognizerResult", &a.destroyResult},
		{"CreateVoiceActivityDetector", &a.createVAD},
		{"DestroyVoiceActivityDetector", &a.destroyVAD},
		{"VoiceActivityDetectorAcceptWaveform", &a.acceptVAD},
		{"VoiceActivityDetectorEmpty", &a.emptyVAD},
		{"VoiceActivityDetectorFront", &a.frontVAD},
		{"VoiceActivityDetectorPop", &a.popVAD},
		{"VoiceActivityDetectorFlush", &a.flushVAD},
		{"DestroySpeechSegment", &a.destroySegment},
		{"CreateOfflinePunctuation", &a.createPunctuation},
		{"DestroyOfflinePunctuation", &a.destroyPunctuation},
		{"OfflinePunctuationAddPunct", &a.addPunctuation},
		{"OfflinePunctuationFreeText", &a.freePunctuationText},
	} {
		name := "SherpaOnnx" + symbol.name
		// These two v2.0.4 symbols omit "Onnx" in the C header.
		if symbol.name == "OfflinePunctuationAddPunct" || symbol.name == "OfflinePunctuationFreeText" {
			name = "Sherpa" + symbol.name
		}
		// RegisterLibFunc panics on a missing symbol; report it as a load error.
		if _, err := purego.Dlsym(a.library, name); err != nil {
			return fmt.Errorf("resolve %s: %w", name, err)
		}
		purego.RegisterLibFunc(symbol.fn, a.library, name)
	}
	return nil
}

// The constructors copy the strings from the caller-owned C config.
func cString(s string) *byte {
	return unsafe.StringData(s + "\x00")
}

func copyCString(p *byte) string {
	if p == nil {
		return ""
	}
	n := 0
	for *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) != 0 {
		n++
	}
	return strings.Clone(unsafe.String(p, n))
}
