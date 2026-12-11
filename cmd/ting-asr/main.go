package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"ting/internal/model"
	"ting/internal/sherpa"
)

type workerError struct {
	code    string
	message string
	exit    int
}

func (e *workerError) Error() string { return e.message }

type emitter func(model.WorkerEvent)

func main() {
	os.Exit(mainCode())
}

func mainCode() int {
	out, err := protocolStdout()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer out.Close()

	if len(os.Args) < 2 || os.Args[1] != "download" {
		// Default signal handling lets the OS interrupt an ONNX call.
		return command(context.Background(), os.Args[1:], out, os.Stderr)
	}

	// Downloads unwind staging files on interruption.
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, unix.SIGTERM)
	defer signal.Stop(signals)
	go func() {
		select {
		case sig := <-signals:
			cancel(downloadSignal(sig.(unix.Signal)))
		case <-ctx.Done():
		}
	}()
	code := command(ctx, os.Args[1:], out, os.Stderr)
	var sig downloadSignal
	if code == 130 && errors.As(context.Cause(ctx), &sig) {
		return 128 + int(sig)
	}
	return code
}

type downloadSignal unix.Signal

func (s downloadSignal) Error() string { return unix.Signal(s).String() }

func protocolStdout() (*os.File, error) {
	// Keep C/C++ diagnostics on stderr while Go writes JSONL to the
	// original stdout. Close the duplicated descriptor on exec.
	fd, err := unix.FcntlInt(os.Stdout.Fd(), unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		return nil, err
	}
	out := os.NewFile(uintptr(fd), "worker JSONL")
	if err := unix.Dup2(int(os.Stderr.Fd()), int(os.Stdout.Fd())); err != nil {
		out.Close()
		return nil, err
	}
	return out, nil
}

func command(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: ting-asr {check-env|download|transcribe}")
		return 2
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	out := json.NewEncoder(stdout)
	out.SetEscapeHTML(false)

	var writeErr error
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	emit := func(event model.WorkerEvent) {
		if writeErr == nil {
			writeErr = out.Encode(wireEvent(event))
			if writeErr != nil {
				cancel()
			}
		}
	}

	switch args[0] {
	case "check-env":
		if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
			return 2
		}
		libDir, err := sherpa.LibraryDir()
		var version string
		if err == nil {
			version, err = sherpa.Probe(libDir)
		}
		probe := struct {
			Arch            string `json:"arch"`
			SherpaAvailable bool   `json:"sherpaAvailable"`
			SherpaVersion   string `json:"sherpaVersion"`
			Error           string `json:"error,omitempty"`
		}{Arch: runtime.GOARCH, SherpaAvailable: err == nil, SherpaVersion: version}
		if err != nil {
			probe.Error = err.Error()
			fmt.Fprintln(stderr, err)
		}
		if err := out.Encode(probe); err != nil {
			return 1
		}
		return 0
	case "download", "transcribe":
	default:
		fmt.Fprintf(stderr, "unknown command: %s\n", args[0])
		return 2
	}

	modelID := flags.String("model-id", "", "model ID")
	modelsDir := flags.String("models-dir", "", "installed models directory")
	registry := flags.String("registry", "", "model registry JSON")
	var mirror, audio string
	var threads int
	if args[0] == "download" {
		flags.StringVar(&mirror, "mirror", "", "download mirror prefix or {url} template")
	} else {
		flags.StringVar(&audio, "audio", "", "16 kHz mono PCM16 WAV")
		flags.IntVar(&threads, "threads", 0, "positive inference thread count")
	}
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return 2
	}
	validThreads := true
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "threads" {
			validThreads = threads > 0 && threads <= math.MaxInt32
		}
	})
	if *modelID == "" || *modelsDir == "" || *registry == "" || (args[0] == "transcribe" && (audio == "" || !validThreads)) {
		flags.Usage()
		return 2
	}
	started := time.Now()
	spec, err := loadModel(*registry, *modelID)
	if err == nil {
		if args[0] == "download" {
			err = download(ctx, *modelsDir, spec.ModelSpec, mirror, emit)
		} else {
			err = transcribe(ctx, spec, *modelsDir, audio, threads, started, emit)
		}
	}
	if writeErr != nil {
		fmt.Fprintln(stderr, writeErr)
		return 1
	}
	if ctx.Err() != nil {
		return 130
	}
	if err != nil {
		var failure *workerError
		if !errors.As(err, &failure) {
			failure = &workerError{args[0] + "_failed", err.Error(), 1}
		}
		emit(model.WorkerEvent{Type: "error", Code: failure.code, Message: failure.message})
		return failure.exit
	}
	return 0
}

// The worker's existing wire format includes zero values for these fields.
func wireEvent(event model.WorkerEvent) any {
	type eventFields model.WorkerEvent
	switch {
	case event.Type == "segment":
		return struct {
			eventFields
			StartMs int64 `json:"startMs"`
		}{eventFields(event), event.StartMs}
	case event.Type == "progress" && event.File != "":
		return struct {
			eventFields
			TotalBytes int64 `json:"totalBytes"`
			Percent    int   `json:"percent"`
		}{eventFields(event), event.TotalBytes, event.Percent}
	case event.Type == "progress":
		return struct {
			eventFields
			Percent int `json:"percent"`
		}{eventFields(event), event.Percent}
	case event.Type == "done" && event.Message == "":
		return struct {
			eventFields
			ElapsedMs    int64 `json:"elapsedMs"`
			SegmentCount int   `json:"segmentCount"`
		}{eventFields(event), event.ElapsedMs, event.SegmentCount}
	default:
		return event
	}
}

// Retain the old default when a SenseVoice registry entry omits useItn.
type registryModel struct {
	model.ModelSpec
	UseITN *bool `json:"useItn"`
}

func loadModel(path, id string) (registryModel, error) {
	var registry struct {
		Models []registryModel `json:"models"`
	}
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &registry)
	}
	if err == nil && registry.Models == nil {
		err = errors.New("models 必须是数组")
	}
	if err == nil {
		for _, spec := range registry.Models {
			if spec.ID == "" {
				err = errors.New("模型缺少 ID")
				break
			}
			if spec.ID == id {
				return spec, nil
			}
		}
	}
	if err != nil {
		return registryModel{}, &workerError{"invalid_registry", fmt.Sprintf("无法读取模型注册表：%v", err), 1}
	}
	return registryModel{}, &workerError{"unknown_model", "未知模型：" + id, 2}
}

func localPath(path string) bool {
	if !filepath.IsLocal(path) || strings.ContainsRune(path, 0) {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

func nonemptyFile(root *os.Root, path string) bool {
	info, err := root.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}
