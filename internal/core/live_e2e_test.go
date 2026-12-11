package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ting/internal/model"
)

// TestLiveChinesePipeline verifies the full real stack end-to-end when
// TING_LIVE_AUDIO points to a real Chinese audio file and SenseVoice-Small is
// installed in TING_LIVE_MODELS (or ~/Library/Application Support/Ting/models).
func TestLiveChinesePipeline(t *testing.T) {
	audioSrc := os.Getenv("TING_LIVE_AUDIO")
	if audioSrc == "" {
		t.Skip("TING_LIVE_AUDIO not set")
	}
	modelsDir := os.Getenv("TING_LIVE_MODELS")
	if modelsDir == "" {
		cfg, err := os.UserConfigDir()
		if err != nil {
			t.Fatal(err)
		}
		modelsDir = filepath.Join(cfg, "Ting", "models")
	}
	workersDir, err := filepath.Abs(filepath.Join("..", "..", "workers"))
	if err != nil {
		t.Fatal(err)
	}

	tmpDir := t.TempDir()
	svc, err := Open(Options{
		DataDir:    tmpDir,
		ModelsDir:  modelsDir,
		WorkersDir: workersDir,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer svc.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// 1. Check real environment & installed model
	env, err := svc.Environment(ctx)
	if err != nil {
		t.Fatalf("Environment: %v", err)
	}
	if !env.AudioDecoderAvailable || !env.SherpaAvailable {
		t.Fatalf("environment not ready: %+v", env)
	}
	t.Logf("Env: arch=%s decoder=%s sherpa=%s", env.Arch, env.AudioDecoder, env.SherpaVersion)

	models, err := svc.Models(ctx)
	if err != nil {
		t.Fatalf("Models: %v", err)
	}
	var senseReady bool
	for _, m := range models {
		if m.Spec.ID == "sensevoice-small-int8" && m.Installed {
			senseReady = true
		}
	}
	if !senseReady {
		t.Fatalf("sensevoice-small-int8 not installed in %s", modelsDir)
	}

	// 2. Import real .m4a file (triggers real native normalization + waveform extraction)
	projs, err := svc.Projects(ctx)
	if err != nil || len(projs) == 0 {
		t.Fatalf("Projects: %v (%d)", err, len(projs))
	}
	created, err := svc.ImportFiles(ctx, projs[0].ID, []string{audioSrc})
	if err != nil || len(created) != 1 {
		t.Fatalf("ImportFiles: %v (len=%d)", err, len(created))
	}
	if err := svc.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle after import: %v", err)
	}
	recID := created[0].ID
	det, err := svc.Recording(ctx, recID)
	if err != nil {
		t.Fatalf("Recording after import: %v", err)
	}
	if det.Recording.Status != model.StatusImported || det.Recording.DurationMs <= 0 || len(det.Recording.Waveform) == 0 {
		t.Fatalf("unexpected imported recording: status=%s dur=%d wf=%d err=%s",
			det.Recording.Status, det.Recording.DurationMs, len(det.Recording.Waveform), det.Recording.LastError)
	}
	t.Logf("Imported WAV: %s (%dms, %d waveform bins)", det.Recording.AudioPath, det.Recording.DurationMs, len(det.Recording.Waveform))

	// 3. Real offline Chinese transcription with SenseVoice-Small + Silero VAD
	_, err = svc.StartTranscribe(ctx, recID, "sensevoice-small-int8")
	if err != nil {
		t.Fatalf("StartTranscribe: %v", err)
	}
	if err := svc.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle after transcribe: %v", err)
	}
	det, err = svc.Recording(ctx, recID)
	if err != nil {
		t.Fatalf("Recording after transcribe: %v", err)
	}
	if det.Recording.Status != model.StatusReady || det.ActiveTranscript == nil || len(det.ActiveTranscript.Segments) == 0 {
		t.Fatalf("transcription failed: status=%s err=%s active=%v",
			det.Recording.Status, det.Recording.LastError, det.ActiveTranscript)
	}
	var fullText strings.Builder
	for _, seg := range det.ActiveTranscript.Segments {
		t.Logf("Segment #%d [%dms-%dms]: %s", seg.Seq, seg.StartMs, seg.EndMs, seg.EffectiveText())
		fullText.WriteString(seg.EffectiveText())
	}
	got := fullText.String()
	if !strings.Contains(got, "小区") && !strings.Contains(got, "食堂") && !strings.Contains(got, "微信") {
		t.Fatalf("unexpected Chinese transcript content: %q", got)
	}

	// 4. Proofreading edit, highlight, undo, redo, search
	firstSeg := det.ActiveTranscript.Segments[0]
	edited := firstSeg.OriginalText + "（已校对）"
	hl := true
	note := "关键调研原话"
	updated, err := svc.UpdateSegment(ctx, firstSeg.ID, model.SegmentPatch{
		EditedText:  &edited,
		Highlighted: &hl,
		Note:        &note,
	})
	if err != nil || !updated.IsEdited() || !updated.Highlighted {
		t.Fatalf("UpdateSegment: %v (%+v)", err, updated)
	}
	if _, err := svc.Undo(ctx, recID); err != nil {
		t.Fatalf("Undo: %v", err)
	}
	if _, err := svc.Redo(ctx, recID); err != nil {
		t.Fatalf("Redo: %v", err)
	}
	hits, err := svc.Search(ctx, "", "已校对")
	if err != nil || len(hits) != 1 {
		t.Fatalf("Search expected 1 hit, got %d (%v)", len(hits), err)
	}

	// 5. Atomic exports (Markdown + SRT + Project batch)
	mdPath := filepath.Join(tmpDir, "out.md")
	if err := svc.ExportTranscript(ctx, det.ActiveTranscript.Summary.ID, model.ExportOptions{
		Format:            model.ExportMarkdown,
		IncludeNotes:      true,
		IncludeTimestamps: true,
	}, mdPath); err != nil {
		t.Fatalf("ExportTranscript md: %v", err)
	}
	mdBytes, err := os.ReadFile(mdPath)
	if err != nil || !strings.Contains(string(mdBytes), "已校对") || !strings.Contains(string(mdBytes), "关键调研原话") {
		t.Fatalf("exported markdown mismatch: %q (%v)", string(mdBytes), err)
	}

	srtPath := filepath.Join(tmpDir, "out.srt")
	if err := svc.ExportTranscript(ctx, det.ActiveTranscript.Summary.ID, model.ExportOptions{
		Format: model.ExportSRT,
	}, srtPath); err != nil {
		t.Fatalf("ExportTranscript srt: %v", err)
	}
	srtBytes, err := os.ReadFile(srtPath)
	if err != nil || !strings.Contains(string(srtBytes), "-->") {
		t.Fatalf("exported srt mismatch: %q (%v)", string(srtBytes), err)
	}

	batchDir := filepath.Join(tmpDir, "batch")
	n, err := svc.ExportProject(ctx, projs[0].ID, model.ExportOptions{Format: model.ExportMarkdownPlain}, batchDir)
	if err != nil || n != 1 {
		t.Fatalf("ExportProject: n=%d err=%v", n, err)
	}
}
