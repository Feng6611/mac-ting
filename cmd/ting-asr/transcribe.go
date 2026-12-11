package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"ting/internal/model"
	"ting/internal/sherpa"
)

func modelFile(root *os.Root, path string) (string, bool, error) {
	if !localPath(path) || filepath.Clean(path) == "." {
		return "", false, fmt.Errorf("不安全的模型路径：%s", path)
	}
	if filepath.Base(path) == "model.int8.onnx" && !nonemptyFile(root, path) {
		fallback := filepath.Join(filepath.Dir(path), "model.onnx")
		if nonemptyFile(root, fallback) {
			path = fallback
		}
	}
	return filepath.Join(root.Name(), path), nonemptyFile(root, path), nil
}

func resolveConfig(spec registryModel, modelsDir string, threads int) (sherpa.Config, error) {
	cfg := sherpa.Config{
		Recognizer: spec.Recognizer, Threads: threads, UseITN: spec.UseITN == nil || *spec.UseITN,
	}
	root, err := os.OpenRoot(modelsDir)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, &workerError{"model_missing", "缺少模型目录：" + modelsDir, 3}
	}
	if err != nil {
		return cfg, err
	}
	defer root.Close()
	for _, file := range []struct {
		relative string
		target   *string
	}{
		{spec.ASRModelPath, &cfg.ASRModelPath}, {spec.TokensPath, &cfg.TokensPath}, {spec.VADModelPath, &cfg.VADModelPath},
	} {
		path, ok, err := modelFile(root, file.relative)
		if err != nil {
			return cfg, err
		}
		if !ok {
			return cfg, &workerError{"model_missing", "缺少模型文件：" + path, 3}
		}
		*file.target = path
	}
	if spec.PunctModelPath != "" {
		path, ok, err := modelFile(root, spec.PunctModelPath)
		if err != nil {
			return cfg, err
		}
		if ok {
			cfg.PunctModelPath = path
		}
	}
	return cfg, nil
}

func transcribe(ctx context.Context, spec registryModel, modelsDir, audio string, threads int, started time.Time, emit emitter) error {
	cfg, err := resolveConfig(spec, modelsDir, threads)
	if err != nil {
		return err
	}
	f, pcm, err := sherpa.OpenWAV(audio)
	if err != nil {
		return &workerError{"audio_invalid", err.Error(), 1}
	}
	defer f.Close()
	emit(model.WorkerEvent{Type: "status", Stage: "loading_model", Message: "正在加载模型..."})
	if cfg.Recognizer != "sense-voice" && cfg.Recognizer != "paraformer" {
		return &workerError{"unsupported_recognizer", "不支持的识别器：" + cfg.Recognizer, 1}
	}
	libDir, err := sherpa.LibraryDir()
	if err != nil {
		return &workerError{"sherpa_unavailable", err.Error(), 1}
	}
	r, err := sherpa.Open(libDir, cfg)
	if errors.Is(err, sherpa.ErrUnavailable) {
		return &workerError{"sherpa_unavailable", fmt.Sprintf("无法加载 sherpa-onnx：%v", err), 1}
	}
	if err != nil {
		return err
	}
	defer r.Close()

	return emitTranscript(ctx, r, pcm, started, emit)
}

type pcmRecognizer interface {
	TranscribePCM(context.Context, *io.SectionReader, func(int64, int64, string), func(int, int)) error
}

func emitTranscript(ctx context.Context, r pcmRecognizer, pcm *io.SectionReader, started time.Time, emit emitter) error {
	seq := 0
	err := r.TranscribePCM(ctx, pcm, func(startMs, endMs int64, text string) {
		seq++
		emit(model.WorkerEvent{Type: "segment", Seq: seq, StartMs: startMs, EndMs: endMs, Text: text})
	}, func(done, total int) {
		emit(model.WorkerEvent{Type: "progress", Done: done, Total: total, Percent: done * 100 / total,
			Message: fmt.Sprintf("正在转写 %d/%d 段", done, total)})
	})
	if errors.Is(err, sherpa.ErrInvalidAudio) {
		return &workerError{"audio_invalid", err.Error(), 1}
	}
	if err != nil {
		return err
	}
	emit(model.WorkerEvent{Type: "done", ElapsedMs: time.Since(started).Milliseconds(), SegmentCount: seq})
	return nil
}
