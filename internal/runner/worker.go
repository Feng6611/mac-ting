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

// resolveHelper prefers the bundled worker. Development builds can use the
// staged resource beside the repository registry or an explicit override.
func resolveHelper(workersDir string) string {
	if override := os.Getenv("TING_ASR_HELPER"); override != "" {
		return override
	}
	if exe, err := os.Executable(); err == nil {
		bundled := filepath.Join(filepath.Dir(exe), "..", "Resources", "ting-asr", "ting-asr")
		if path, err := exec.LookPath(bundled); err == nil {
			return path
		}
	}
	return filepath.Join(filepath.Dir(workersDir), "resources", "darwin", "ting-asr", "ting-asr")
}

func CheckEnv(ctx context.Context, workersDir, modelsDir, audioDecoder string) (model.EnvStatus, error) {
	decoder, hasDecoder := media.FindDecoder(audioDecoder)
	status := model.EnvStatus{
		Arch: runtime.GOARCH, AudioDecoderAvailable: hasDecoder, AudioDecoder: decoder,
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
			SherpaAvailable bool   `json:"sherpaAvailable"`
			SherpaVersion   string `json:"sherpaVersion"`
			Error           string `json:"error"`
		}
		err = json.Unmarshal(out, &probe)
		if err == nil {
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
	cmd := exec.CommandContext(ctx, resolveHelper(workersDir), args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	sig := syscall.SIGKILL
	if len(args) != 0 && args[0] == "download" {
		sig = syscall.SIGTERM // allow staging cleanup, with WaitDelay as a backstop
	}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, sig)
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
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
	var streamErr, eventErr error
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
			eventErr = fmt.Errorf("worker error %s: %s", event.Code, event.Message)
		}
		if streamErr != nil {
			break
		}
	}
	if streamErr == nil {
		streamErr = lines.Err()
	}
	if streamErr != nil {
		_ = stdout.Close()
		_ = cmd.Cancel()
	}
	waitErr := cmd.Wait()
	if streamErr != nil {
		return workerError(ctx, streamErr, &stderr)
	}
	if eventErr != nil {
		return workerError(ctx, eventErr, &stderr)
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
