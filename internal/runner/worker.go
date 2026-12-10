package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"ting/internal/media"
	"ting/internal/model"
)

// Backend callbacks are invoked synchronously, in event order, before the
// method returns. Implementations return promptly when ctx is canceled.
type Backend interface {
	Download(ctx context.Context, modelID, modelsDir, mirrorPrefix string, onEvent func(model.WorkerEvent)) error
	Transcribe(ctx context.Context, audioPath, modelID, modelsDir string, onEvent func(model.WorkerEvent)) error
}

type Worker struct {
	WorkersDir string
}

var _ Backend = Worker{}

func findUV() (string, bool) {
	for _, candidate := range []string{"uv", "/opt/homebrew/bin/uv", "/usr/local/bin/uv"} {
		if path, err := exec.LookPath(candidate); err == nil {
			return path, true
		}
	}
	return "", false
}

func defaultUserVenvDir() string {
	if env := os.Getenv("UV_PROJECT_ENVIRONMENT"); env != "" {
		return env
	}
	if cfg, err := os.UserConfigDir(); err == nil {
		return filepath.Join(cfg, "Ting", "venv")
	}
	return ""
}

func ResolveCommand(workersDir string) []string {
	script := filepath.Join(workersDir, "asr_worker.py")
	if python := os.Getenv("TING_PYTHON"); python != "" {
		return []string{python, script}
	}
	venv := filepath.Join(workersDir, ".venv", "bin", "python")
	if path, err := exec.LookPath(venv); err == nil {
		return []string{path, script}
	}
	if userVenv := defaultUserVenvDir(); userVenv != "" {
		if path, err := exec.LookPath(filepath.Join(userVenv, "bin", "python")); err == nil {
			return []string{path, script}
		}
	}
	if uv, ok := findUV(); ok {
		return []string{uv, "run", "--project", workersDir, "python", script}
	}
	return []string{"python3", script}
}

func CheckEnv(ctx context.Context, workersDir, modelsDir, ffmpegPath string) (model.EnvStatus, error) {
	ffmpeg, hasFFmpeg := media.FindFFmpeg(ffmpegPath)
	_, hasUV := findUV()
	status := model.EnvStatus{
		Arch: runtime.GOARCH, FFmpegAvailable: hasFFmpeg, FFmpegPath: ffmpeg, UVAvailable: hasUV,
		ModelsDir: modelsDir, WorkersDir: workersDir,
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := workerCommand(probeCtx, workersDir, "check-env")
	var stderr outputTail
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return status, ctx.Err()
	}
	if err == nil {
		var probe struct {
			PythonPath      string `json:"pythonPath"`
			SherpaAvailable bool   `json:"sherpaAvailable"`
			SherpaVersion   string `json:"sherpaVersion"`
			Error           string `json:"error"`
		}
		err = json.Unmarshal(out, &probe)
		if err == nil {
			status.PythonPath = probe.PythonPath
			status.SherpaAvailable = probe.SherpaAvailable
			status.SherpaVersion = probe.SherpaVersion
			status.Error = probe.Error
		}
	}
	if err != nil {
		status.SherpaAvailable = false
		status.Error = workerError(probeCtx, err, &stderr).Error()
	}
	return status, nil
}

func (w Worker) Download(ctx context.Context, modelID, modelsDir, mirrorPrefix string, onEvent func(model.WorkerEvent)) error {
	args := []string{"download", "--model-id", modelID, "--models-dir", modelsDir, "--registry", filepath.Join(w.WorkersDir, "models.json")}
	if mirrorPrefix != "" {
		args = append(args, "--mirror", mirrorPrefix)
	}
	return w.stream(ctx, onEvent, args...)
}

func (w Worker) Transcribe(ctx context.Context, audioPath, modelID, modelsDir string, onEvent func(model.WorkerEvent)) error {
	return w.stream(ctx, onEvent, "transcribe", "--audio", audioPath, "--model-id", modelID, "--models-dir",
		modelsDir, "--registry", filepath.Join(w.WorkersDir, "models.json"))
}

func workerCommand(ctx context.Context, workersDir string, args ...string) *exec.Cmd {
	base := ResolveCommand(workersDir)
	cmd := exec.CommandContext(ctx, base[0], append(base[1:], args...)...)
	// Keep uv's virtualenv in a writable user dir when workersDir lives inside a read-only .app bundle.
	if os.Getenv("UV_PROJECT_ENVIRONMENT") == "" {
		if venv := defaultUserVenvDir(); venv != "" {
			cmd.Env = append(os.Environ(), "UV_PROJECT_ENVIRONMENT="+venv)
		}
	}
	// uv may spawn a Python child. Cancel the process group, including that child.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			if err == syscall.ESRCH {
				return os.ErrProcessDone
			}
			return err
		}
		return nil
	}
	cmd.WaitDelay = time.Second
	return cmd
}

func (w Worker) stream(ctx context.Context, onEvent func(model.WorkerEvent), args ...string) error {
	cmd := workerCommand(ctx, w.WorkersDir, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr outputTail
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		stdout.Close()
		return workerError(ctx, err, &stderr)
	}
	lines := bufio.NewScanner(stdout)
	lines.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var streamErr error
	done := false
	for lines.Scan() {
		if len(bytes.TrimSpace(lines.Bytes())) == 0 {
			continue
		}
		var event model.WorkerEvent
		if err := json.Unmarshal(lines.Bytes(), &event); err != nil {
			streamErr = fmt.Errorf("invalid worker JSONL: %w", err)
			break
		}
		if onEvent != nil {
			onEvent(event)
		}
		switch event.Type {
		case "done":
			done = true
		case "error":
			streamErr = fmt.Errorf("worker error %s: %s", event.Code, event.Message)
		}
		if streamErr != nil {
			break
		}
	}
	if streamErr == nil {
		streamErr = lines.Err()
	}
	if streamErr != nil {
		_ = cmd.Cancel()
	}
	waitErr := cmd.Wait()
	if streamErr != nil {
		return workerError(ctx, streamErr, &stderr)
	}
	if waitErr != nil {
		return workerError(ctx, waitErr, &stderr)
	}
	if !done {
		return workerError(ctx, fmt.Errorf("worker exited without a done event"), &stderr)
	}
	return ctx.Err()
}

const stderrLimit = 8 * 1024

type outputTail struct {
	data []byte
}

func (tail *outputTail) Write(data []byte) (int, error) {
	if len(data) >= stderrLimit {
		tail.data = append(tail.data[:0], data[len(data)-stderrLimit:]...)
	} else {
		if keep := stderrLimit - len(data); len(tail.data) > keep {
			n := copy(tail.data, tail.data[len(tail.data)-keep:])
			tail.data = tail.data[:n]
		}
		tail.data = append(tail.data, data...)
	}
	return len(data), nil
}

func workerError(ctx context.Context, err error, stderr *outputTail) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if message := strings.TrimSpace(string(stderr.data)); message != "" {
		return fmt.Errorf("%w: %s", err, message)
	}
	return err
}
