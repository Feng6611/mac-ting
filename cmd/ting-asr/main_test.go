package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"ting/internal/model"
)

func writeFixture(t *testing.T, dir, name, data string) string {
	t.Helper()
	file := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestCheckEnv(t *testing.T) {
	t.Setenv("TING_SHERPA_LIB", t.TempDir())
	var out, stderr bytes.Buffer
	if code := command(t.Context(), []string{"check-env"}, &out, &stderr); code != 0 {
		t.Fatal(code)
	}
	var status model.EnvStatus
	if err := json.Unmarshal(out.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Arch == "" || status.SherpaAvailable || status.Error == "" || stderr.Len() == 0 {
		t.Fatalf("unexpected probe: %s, stderr: %s", &out, &stderr)
	}
}

func TestCommandErrors(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name, data, code string
		exit             int
	}{
		{"invalid", `{"models":{}}`, "invalid_registry", 1},
		{"unknown", `{"models":[]}`, "unknown_model", 2},
		{"missing", `{"models":[{"id":"demo","asrModelPath":"model.onnx","tokensPath":"tokens.txt","vadModelPath":"vad.onnx"}]}`, "model_missing", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := writeFixture(t, dir, tc.name+".json", tc.data)
			var out bytes.Buffer
			args := []string{"transcribe", "--model-id", "demo", "--registry", registry, "--models-dir", dir, "--audio", "audio.wav"}
			if code := command(t.Context(), args, &out, io.Discard); code != tc.exit {
				t.Fatalf("exit %d: %s", code, &out)
			}
			var event model.WorkerEvent
			if err := json.Unmarshal(out.Bytes(), &event); err != nil {
				t.Fatal(err)
			}
			if event.Type != "error" || event.Code != tc.code {
				t.Fatalf("unexpected event: %+v", event)
			}
		})
	}
}

func TestModelPathsAndITN(t *testing.T) {
	dir := t.TempDir()
	data := `{"models":[{"id":"demo","recognizer":"sense-voice","asrModelPath":"asr/model.int8.onnx","tokensPath":"asr/tokens.txt","vadModelPath":"vad.onnx","punctModelPath":"punct.onnx"`
	for _, name := range []string{"asr/model.onnx", "asr/tokens.txt", "vad.onnx", "punct.onnx"} {
		writeFixture(t, dir, name, "data")
	}
	for _, tc := range []struct {
		flag    string
		enabled bool
	}{{"", true}, {`,"useItn":false`, false}} {
		spec, err := loadModel(writeFixture(t, dir, "registry.json", data+tc.flag+`}]}`), "demo")
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := resolveConfig(spec, dir, 3)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.UseITN != tc.enabled || cfg.Threads != 3 || cfg.ASRModelPath != filepath.Join(dir, "asr/model.onnx") || cfg.PunctModelPath != filepath.Join(dir, "punct.onnx") {
			t.Fatalf("unexpected config: %+v", cfg)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.Symlink(writeFixture(t, t.TempDir(), "model.onnx", "outside"), filepath.Join(dir, "escape.onnx")); err != nil {
		t.Fatal(err)
	}
	if _, ready, err := modelFile(root, "escape.onnx"); ready || err != nil {
		t.Fatalf("outside model: ready=%v err=%v", ready, err)
	}
	if _, _, err := modelFile(root, "asr/../vad.onnx"); err == nil {
		t.Fatal("accepted traversal")
	}
}

type fakePCM struct{}

func (fakePCM) TranscribePCM(_ context.Context, _ *io.SectionReader, segment func(int64, int64, string), progress func(int, int)) error {
	segment(0, 32, "你好世界。")
	progress(1, 2)
	progress(2, 2) // the second VAD span decoded to empty text
	return nil
}

func TestTranscribeEvents(t *testing.T) {
	var got []map[string]any
	err := emitTranscript(t.Context(), fakePCM{}, nil, time.Now(), func(event model.WorkerEvent) {
		data, err := json.Marshal(wireEvent(event))
		if err != nil {
			t.Fatal(err)
		}
		var item map[string]any
		if err := json.Unmarshal(data, &item); err != nil {
			t.Fatal(err)
		}
		got = append(got, item)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 || got[3]["elapsedMs"] == nil {
		t.Fatalf("unexpected events: %v", got)
	}
	delete(got[3], "elapsedMs")
	var want []map[string]any
	if err := json.Unmarshal([]byte(`[
		{"type":"segment","seq":1,"startMs":0,"endMs":32,"text":"你好世界。"},
		{"type":"progress","done":1,"total":2,"percent":50,"message":"正在转写 1/2 段"},
		{"type":"progress","done":2,"total":2,"percent":100,"message":"正在转写 2/2 段"},
		{"type":"done","segmentCount":1}
	]`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	data, err := json.Marshal(wireEvent(model.WorkerEvent{Type: "progress", File: "audio", Downloaded: 10}))
	if err != nil || !strings.Contains(string(data), `"totalBytes":0`) || !strings.Contains(string(data), `"percent":0`) {
		t.Fatalf("unexpected download event: %s, %v", data, err)
	}
}

func TestCanceledDownload(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	dir := t.TempDir()
	err := download(ctx, dir, model.ModelSpec{Assets: []model.ModelAsset{{}}}, "", func(model.WorkerEvent) { t.Error("unexpected event") })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestProtocolStdout(t *testing.T) {
	const childEnv = "TING_TEST_PROTOCOL_STDOUT"
	if os.Getenv(childEnv) == "1" {
		out, err := protocolStdout()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		// Simulate an ONNX diagnostic written directly to file descriptor 1.
		_, err = unix.Write(1, []byte("native diagnostic\n"))
		if err != nil {
			os.Exit(1)
		}
		code := command(t.Context(), []string{"check-env"}, out, os.Stderr)
		out.Close()
		os.Exit(code)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestProtocolStdout$")
	cmd.Env = append(os.Environ(), childEnv+"=1", "TING_SHERPA_LIB="+t.TempDir())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("child: %v, stderr: %s", err, &stderr)
	}
	if !json.Valid(out) || !strings.Contains(stderr.String(), "native diagnostic") {
		t.Fatalf("stdout %q stderr %q", out, &stderr)
	}
}
