package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"ting/internal/model"
)

func TestWorkerStreamsAndCancels(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TING_PYTHON", "/bin/sh")
	script := `case "$1" in
check-env) printf '%s\n' '{"arch":"worker","pythonPath":"fake-python","sherpaAvailable":true,"sherpaVersion":"test"}' ;;
download)
  [ "$2" = --model-id ] && [ "$3" = demo ] && [ "${9}" = https://mirror.invalid/ ] || exit 1
  printf '%s\n' '{"type":"progress","percent":50}' '{"type":"done"}' ;;
transcribe)
  case "$3" in
    fail) printf '%s\n' 'recognizer failed' >&2; exit 2 ;;
    cancel) printf '%s\n' '{"type":"segment","text":"等待"}'; sleep 60 ;;
    *) printf '%s\n' '{"type":"segment","text":"调研"}' '{"type":"done","elapsedMs":20}' ;;
  esac ;;
esac`
	if err := os.WriteFile(filepath.Join(dir, "asr_worker.py"), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := CheckEnv(t.Context(), dir, dir, "")
	if err != nil || !env.SherpaAvailable || env.SherpaVersion != "test" || env.Arch != runtime.GOARCH {
		t.Fatalf("unexpected environment: %+v, %v", env, err)
	}
	worker := Worker{WorkersDir: dir}
	var events []model.WorkerEvent
	collect := func(e model.WorkerEvent) { events = append(events, e) }
	if err := worker.Download(t.Context(), "demo", dir, "https://mirror.invalid/", collect); err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Percent != 50 || events[1].Type != "done" {
		t.Fatalf("unexpected download events: %+v", events)
	}
	events = nil
	if err := worker.Transcribe(t.Context(), "test.wav", "demo", dir, collect); err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Text != "调研" || events[1].ElapsedMs != 20 {
		t.Fatalf("unexpected transcription events: %+v", events)
	}
	if err := worker.Transcribe(t.Context(), "fail", "demo", dir, nil); err == nil || !strings.Contains(err.Error(), "recognizer failed") {
		t.Fatalf("expected stderr in error, got %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err = worker.Transcribe(ctx, "cancel", "demo", dir, func(model.WorkerEvent) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation during streaming, got %v", err)
	}
}

func TestSharedAssetsSurviveModelDeletion(t *testing.T) {
	dir := t.TempDir()
	registry, err := LoadRegistry("../../workers/models.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range registry.Models {
		for _, asset := range spec.Assets {
			target := filepath.Join(dir, asset.TargetDir)
			if err := os.MkdirAll(target, 0o700); err != nil {
				t.Fatal(err)
			}
			for _, name := range asset.CheckFiles {
				if err := os.WriteFile(filepath.Join(target, name), []byte("asset"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	spec := registry.Models[1]
	info, err := ModelStatus(spec, dir)
	if err != nil || !info.Installed || info.DiskBytes != 25 {
		t.Fatalf("unexpected model info: %+v, %v", info, err)
	}
	if err := DeleteModel(spec, dir, registry.Models...); err != nil {
		t.Fatal(err)
	}
	info, err = ModelStatus(spec, dir)
	if err != nil || info.Installed {
		t.Fatalf("deleted model still installed: %+v, %v", info, err)
	}
	for _, neighbor := range []model.ModelSpec{registry.Models[0], registry.Models[2]} {
		info, err = ModelStatus(neighbor, dir)
		if err != nil || !info.Installed {
			t.Fatalf("shared assets were removed: %+v, %v", info, err)
		}
	}
}
