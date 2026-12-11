package core

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"ting/internal/model"
	"ting/internal/runner"
)

type controlledRunner struct {
	started chan chan struct{}
}

func (r controlledRunner) Download(context.Context, string, string, string, func(model.WorkerEvent)) error {
	return errors.New("unexpected download")
}

func (r controlledRunner) Transcribe(ctx context.Context, _, _, _ string, emit func(model.WorkerEvent)) error {
	release := make(chan struct{})
	select {
	case r.started <- release:
	case <-ctx.Done():
		return ctx.Err()
	}
	emit(model.WorkerEvent{Type: "segment", Seq: 0, StartMs: 200, EndMs: 1530, Text: "原始访谈"})
	emit(model.WorkerEvent{Type: "progress", Percent: 40})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-release:
		emit(model.WorkerEvent{Type: "done", ElapsedMs: 34, SegmentCount: 1})
		return nil
	}
}

func TestImportSerialTranscriptionAndExport(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	workDir := t.TempDir()
	modelsDir := filepath.Join(workDir, "models")
	workersDir, err := filepath.Abs("../../workers")
	require(t, err)
	registry, err := runner.LoadRegistry(filepath.Join(workersDir, "models.json"))
	require(t, err)
	spec := registry.Models[0]
	for _, asset := range spec.Assets {
		dir := filepath.Join(modelsDir, asset.TargetDir)
		require(t, os.MkdirAll(dir, 0o700))
		for _, name := range asset.CheckFiles {
			require(t, os.WriteFile(filepath.Join(dir, name), []byte("model"), 0o600))
		}
	}

	// Hold normalization until the test has observed the importing state.
	ffmpeg := filepath.Join(workDir, "ffmpeg-test")
	gate := filepath.Join(workDir, "import-gate")
	require(t, os.WriteFile(ffmpeg, []byte(`#!/bin/sh
while [ "$1" != "-i" ]; do shift; done
src=$2
for dst do :; done
if [ "$dst" = "-" ]; then
    echo '[Parsed_astats_1 @ test] Peak level dB: -3' >&2
    echo '[Parsed_astats_1 @ test] RMS level dB: -18' >&2
    exit 0
fi
read -r signal < "$TING_TEST_IMPORT_GATE"
cp "$src" "$dst"
`), 0o700))
	t.Setenv("TING_TEST_IMPORT_GATE", gate)
	require(t, syscall.Mkfifo(gate, 0o600))
	gateFile, err := os.OpenFile(gate, os.O_RDWR, 0)
	require(t, err)
	defer gateFile.Close()

	backend := controlledRunner{started: make(chan chan struct{}, 1)}
	s, err := Open(Options{DataDir: workDir, WorkersDir: workersDir, FFmpegPath: ffmpeg, Runner: backend})
	require(t, err)
	t.Cleanup(func() { require(t, s.Close()) })
	changes := make(chan struct{}, 1)
	defer s.Subscribe(func(event model.Event) {
		if event.Kind == model.EventTranscriptUpdated {
			select {
			case changes <- struct{}{}:
			default:
			}
		}
	})()

	input := filepath.Join(workDir, "input")
	for _, subdir := range []string{"a", "b", "c"} {
		dir := filepath.Join(input, subdir)
		require(t, os.MkdirAll(dir, 0o700))
		writeWAV(t, filepath.Join(dir, "访谈.WAV"))
	}
	require(t, os.WriteFile(filepath.Join(input, "ignored.txt"), nil, 0o600))
	if _, err := s.ImportFiles(ctx, "", []string{filepath.Join(input, "ignored.txt")}); !errors.Is(err, model.ErrUnsupportedFile) {
		t.Fatalf("expected unsupported file, got %v", err)
	}
	records, err := s.ImportFiles(ctx, "", []string{input})
	require(t, err)
	if len(records) != 3 || records[0].Status != model.StatusImporting {
		t.Fatalf("expected three importing records: %+v", records)
	}
	first, second := records[0].ID, records[1].ID
	if _, err := s.StartTranscribe(ctx, first, spec.ID); !errors.Is(err, model.ErrAudioNotReady) {
		t.Fatalf("expected audio not ready during import, got %v", err)
	}
	_, err = gateFile.WriteString("ready\nready\nready\n")
	require(t, err)
	require(t, s.WaitIdle(ctx))
	detail, err := s.Recording(ctx, first)
	require(t, err)
	if detail.Recording.Status != model.StatusImported || detail.Recording.DurationMs != 2000 ||
		len(detail.Recording.Waveform) != 200 {
		t.Fatalf("unexpected imported recording: %+v", detail.Recording)
	}
	if _, err := s.StartTranscribe(ctx, first, registry.Models[1].ID); !errors.Is(err, model.ErrModelNotReady) {
		t.Fatalf("expected missing-model error, got %v", err)
	}

	job, err := s.StartTranscribe(ctx, first, spec.ID)
	require(t, err)
	release := nextRun(t, ctx, backend)
	initial := awaitSegment(t, ctx, s, job.TranscriptID, changes)
	detail, err = s.Recording(ctx, first)
	require(t, err)
	if detail.Recording.ActiveTranscriptID != "" || initial.Summary.Status != model.TranscriptRunning {
		t.Fatalf("running transcript activated early: %+v", detail.Recording)
	}
	queued, err := s.StartTranscribe(ctx, second, spec.ID)
	require(t, err)
	jobs, err := s.Jobs(ctx)
	require(t, err)
	if len(jobs) < 1 || jobs[0].ID != queued.ID || jobs[0].State != model.JobQueued {
		t.Fatalf("second ASR run was not queued: %+v", jobs)
	}
	require(t, s.CancelJob(ctx, queued.ID))
	assertTranscriptState(t, ctx, s, queued, model.TranscriptCanceled)
	close(release)
	require(t, s.WaitIdle(ctx))
	assertTranscriptState(t, ctx, s, job, model.TranscriptDone)

	title := "../../访谈:笔记"
	_, err = s.UpdateRecording(ctx, first, model.RecordingPatch{Title: &title, Status: new(model.StatusReviewed)})
	require(t, err)
	_, err = s.UpdateRecording(ctx, second, model.RecordingPatch{Title: &title})
	require(t, err)
	_, err = s.UpdateSegment(ctx, initial.Segments[0].ID, model.SegmentPatch{
		EditedText: new("人工修订"), Highlighted: new(true), Note: new("待核实"),
	})
	require(t, err)
	rerun, err := s.StartTranscribe(ctx, first, spec.ID)
	require(t, err)
	rerunRelease := nextRun(t, ctx, backend)
	awaitSegment(t, ctx, s, rerun.TranscriptID, changes)
	detail, err = s.Recording(ctx, first)
	require(t, err)
	if detail.Recording.ActiveTranscriptID != job.TranscriptID {
		t.Fatal("re-transcribing activated the new transcript before completion")
	}
	close(rerunRelease)
	require(t, s.WaitIdle(ctx))
	detail, err = s.Recording(ctx, first)
	require(t, err)
	if detail.Recording.ActiveTranscriptID != rerun.TranscriptID || detail.Recording.Status != model.StatusReviewed {
		t.Fatalf("unexpected completed re-transcription state: %+v", detail.Recording)
	}
	prior, err := s.Transcript(ctx, job.TranscriptID)
	require(t, err)
	if prior.Segments[0].EffectiveText() != "人工修订" || !prior.Segments[0].Highlighted {
		t.Fatalf("re-transcription lost earlier edits: %+v", prior.Segments)
	}

	running, err := s.StartTranscribe(ctx, second, spec.ID)
	require(t, err)
	nextRun(t, ctx, backend)
	awaitSegment(t, ctx, s, running.TranscriptID, changes)
	require(t, s.CancelJob(ctx, running.ID))
	require(t, s.WaitIdle(ctx))
	assertTranscriptState(t, ctx, s, running, model.TranscriptCanceled)
	retry, err := s.StartTranscribe(ctx, second, spec.ID)
	require(t, err)
	close(nextRun(t, ctx, backend))
	require(t, s.WaitIdle(ctx))
	assertTranscriptState(t, ctx, s, retry, model.TranscriptDone)

	require(t, s.SetActiveTranscript(ctx, first, job.TranscriptID))
	srt, err := s.FormatTranscript(ctx, job.TranscriptID, model.ExportOptions{
		Format: model.ExportSRT, HighlightedOnly: true, IncludeNotes: true,
	})
	require(t, err)
	if srt != "1\n00:00:00,200 --> 00:00:01,530\n人工修订\n批注：待核实\n\n" {
		t.Fatalf("unexpected subtitle export: %q", srt)
	}
	plain, err := s.FormatTranscript(ctx, job.TranscriptID, model.ExportOptions{Format: model.ExportMarkdownPlain})
	require(t, err)
	if strings.Contains(plain, "[00:00]") || strings.Contains(plain, "待核实") || !strings.Contains(plain, "人工修订") {
		t.Fatalf("unexpected plain Markdown: %q", plain)
	}
	outDir := filepath.Join(workDir, "exports")
	n, err := s.ExportProject(ctx, records[0].ProjectID, model.ExportOptions{Format: model.ExportTXT}, outDir)
	require(t, err)
	files, err := os.ReadDir(outDir)
	require(t, err)
	if n != 2 || len(files) != 2 {
		t.Fatalf("expected two distinct export files, got %d: %v", n, files)
	}
	for _, file := range files {
		if strings.ContainsAny(file.Name(), "/:") || !strings.HasSuffix(file.Name(), ".txt") {
			t.Fatalf("unsafe export name %q", file.Name())
		}
	}
	path := filepath.Join(outDir, "single.json")
	require(t, s.ExportTranscript(ctx, job.TranscriptID, model.ExportOptions{Format: model.ExportJSON}, path))
	data, err := os.ReadFile(path)
	require(t, err)
	if !strings.Contains(string(data), `"text": "人工修订"`) || strings.Contains(string(data), "待核实") {
		t.Fatalf("unexpected JSON export: %s", data)
	}
	require(t, s.DeleteRecording(ctx, first))
	if _, err := os.Stat(detail.Recording.AudioPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("managed audio was not removed: %v", err)
	}
}

func writeWAV(t *testing.T, path string) {
	t.Helper()
	size := 64000
	buf := make([]byte, 44+size)
	copy(buf, "RIFF")
	binary.LittleEndian.PutUint32(buf[4:], uint32(len(buf)-8))
	copy(buf[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(buf[16:], 16)
	binary.LittleEndian.PutUint16(buf[20:], 1)
	binary.LittleEndian.PutUint16(buf[22:], 1)
	binary.LittleEndian.PutUint32(buf[24:], 16000)
	binary.LittleEndian.PutUint32(buf[28:], 32000)
	binary.LittleEndian.PutUint16(buf[32:], 2)
	binary.LittleEndian.PutUint16(buf[34:], 16)
	copy(buf[36:], "data")
	binary.LittleEndian.PutUint32(buf[40:], uint32(size))
	require(t, os.WriteFile(path, buf, 0o600))
}

func require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func nextRun(t *testing.T, ctx context.Context, backend controlledRunner) chan struct{} {
	t.Helper()
	select {
	case release := <-backend.started:
		return release
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		return nil
	}
}

func awaitSegment(t *testing.T, ctx context.Context, s *Service, id string, changed <-chan struct{}) model.TranscriptDetail {
	t.Helper()
	for {
		transcript, err := s.Transcript(ctx, id)
		require(t, err)
		if len(transcript.Segments) == 1 {
			return transcript
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func assertTranscriptState(t *testing.T, ctx context.Context, s *Service, job model.Job, state model.TranscriptStatus) {
	t.Helper()
	detail, err := s.Transcript(ctx, job.TranscriptID)
	require(t, err)
	if detail.Summary.Status != state {
		t.Fatalf("transcript %s: got %+v, want %s", job.TranscriptID, detail.Summary, state)
	}
}
