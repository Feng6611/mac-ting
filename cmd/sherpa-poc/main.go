//go:build darwin && (arm64 || amd64)

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"ting/internal/sherpa"
)

func main() {
	libDir := flag.String("lib-dir", "", "directory containing the sherpa-onnx v2.0.4 dylibs")
	modelsDir := flag.String("models-dir", "", "Ting models directory")
	audio := flag.String("audio", "", "16 kHz mono signed 16-bit PCM WAV")
	flag.Parse()
	if *libDir == "" || *modelsDir == "" || *audio == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, *libDir, *modelsDir, *audio); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, libDir, modelsDir, audio string) (err error) {
	started := time.Now()
	r, err := sherpa.Open(libDir, sherpa.SenseVoiceConfig(modelsDir))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, r.Close()) }()

	out := json.NewEncoder(os.Stdout)
	out.SetEscapeHTML(false)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var writeErr error
	seq := 0
	err = r.TranscribeWAV(ctx, audio, func(startMs, endMs int64, text string) {
		seq++
		// startMs can be zero and is required in the worker's wire format.
		writeErr = out.Encode(struct {
			Type    string `json:"type"`
			Seq     int    `json:"seq"`
			StartMs int64  `json:"startMs"`
			EndMs   int64  `json:"endMs"`
			Text    string `json:"text"`
		}{"segment", seq, startMs, endMs, text})
		if writeErr != nil {
			cancel()
		}
	})
	if writeErr != nil {
		return writeErr
	}
	if err != nil {
		return err
	}
	return out.Encode(struct {
		Type         string `json:"type"`
		ElapsedMs    int64  `json:"elapsedMs"`
		SegmentCount int    `json:"segmentCount"`
	}{"done", time.Since(started).Milliseconds(), seq})
}
