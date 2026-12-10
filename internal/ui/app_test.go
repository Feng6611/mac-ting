package ui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"ting/internal/fake"
	"ting/internal/model"
)

func newTestApp(t *testing.T) (*App, *ui.Tester, *fake.Service) {
	t.Helper()
	svc := fake.New()
	t.Cleanup(func() { _ = svc.Close() })
	a := New(svc)
	t.Cleanup(a.Close)
	a.Start()
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	tt.Frame()
	return a, tt, svc
}

func TestInitialLoadAndSwitchRecording(t *testing.T) {
	a, tt, _ := newTestApp(t)
	if len(a.projects) != 2 {
		t.Fatalf("expected 2 projects, got %d", len(a.projects))
	}
	if len(a.recordings) != 3 {
		t.Fatalf("expected 3 recordings, got %d", len(a.recordings))
	}
	if a.detail == nil || a.detail.Recording.ID != "rec-1" {
		t.Fatalf("expected rec-1 selected, got %+v", a.detail)
	}
	if a.detail.ActiveTranscript == nil || len(a.detail.ActiveTranscript.Segments) != 5 {
		t.Fatalf("expected 5 segments on rec-1")
	}

	// Switch to rec-3 (untranscribed) and verify frames render cleanly.
	a.selectRecording("rec-3")
	tt.Frame()
	tt.Frame()
	if a.detail == nil || a.detail.Recording.ID != "rec-3" {
		t.Fatalf("expected rec-3 selected")
	}
	if a.detail.ActiveTranscript != nil {
		t.Fatalf("expected rec-3 to have no transcript yet")
	}

	// Switch back to rec-1.
	a.selectRecording("rec-1")
	tt.Frame()
	if a.detail.ActiveTranscript == nil {
		t.Fatalf("expected rec-1 active transcript restored")
	}
}

func TestVersionSwitchAndInlineEditUndoRevert(t *testing.T) {
	a, tt, _ := newTestApp(t)

	// Switch transcript version tr-1a -> tr-1b
	a.switchTranscript("rec-1", "tr-1b")
	tt.Frame()
	if a.detail.ActiveTranscript.Summary.ID != "tr-1b" {
		t.Fatalf("expected tr-1b active, got %s", a.detail.ActiveTranscript.Summary.ID)
	}
	if len(a.detail.ActiveTranscript.Segments) != 4 {
		t.Fatalf("expected 4 segments on tr-1b, got %d", len(a.detail.ActiveTranscript.Segments))
	}

	// Switch back to tr-1a and edit first segment
	a.switchTranscript("rec-1", "tr-1a")
	tt.Frame()
	seg := a.detail.ActiveTranscript.Segments[0]
	a.beginEditSegment(seg)
	tt.Frame()
	a.editDraft = "修订后的第一句调研原话。"
	a.editNote = "重点复核"
	a.commitEditSegment()
	tt.Frame()

	got := a.detail.ActiveTranscript.Segments[0]
	if got.EffectiveText() != "修订后的第一句调研原话。" || !got.IsEdited() {
		t.Fatalf("segment edit did not apply: %+v", got)
	}
	if got.Note != "重点复核" {
		t.Fatalf("segment note did not save: %q", got.Note)
	}

	// Undo restores prior text
	a.undo()
	tt.Frame()
	got = a.detail.ActiveTranscript.Segments[0]
	if got.EffectiveText() != seg.OriginalText {
		t.Fatalf("undo did not restore text: got %q want %q", got.EffectiveText(), seg.OriginalText)
	}

	// Redo reapplies text, then Revert restores original
	a.redo()
	tt.Frame()
	if a.detail.ActiveTranscript.Segments[0].EffectiveText() != "修订后的第一句调研原话。" {
		t.Fatalf("redo did not reapply edit")
	}
	a.revertSegment(seg.ID)
	tt.Frame()
	if a.detail.ActiveTranscript.Segments[0].IsEdited() {
		t.Fatalf("revert should clear edited state")
	}
}

func TestHighlightFilterSearchAndModals(t *testing.T) {
	a, tt, _ := newTestApp(t)

	// Filter to highlighted segments
	a.segFilter = segFilterHighlighted
	tt.Frame()
	hl := a.filteredSegments()
	if len(hl) != 2 {
		t.Fatalf("expected 2 highlighted segments, got %d", len(hl))
	}
	a.segFilter = segFilterAll
	tt.Frame()

	// Cross-recording search
	a.searchQuery = "日间照料"
	a.runSearch(a.searchQuery)
	tt.Frame()
	if len(a.searchHits) == 0 || a.searchHits[0].RecordingID != "rec-2" {
		t.Fatalf("expected hit in rec-2, got %+v", a.searchHits)
	}
	a.jumpToHit(a.searchHits[0])
	tt.Frame()
	if a.selectedRecID != "rec-2" {
		t.Fatalf("expected jumpToHit to select rec-2, got %s", a.selectedRecID)
	}

	// Open & close Model Manager modal across multiple frames
	a.modelsM.open = true
	tt.Frame()
	tt.Frame()
	a.modelsM.open = false
	tt.Frame()

	// Open Export modal and switch format to SRT
	a.openExportModal()
	tt.Frame()
	if !strings.Contains(a.exportM.preview, "日间照料") {
		t.Fatalf("expected export preview to contain transcript text, got %q", a.exportM.preview)
	}
	a.exportM.formatIdx = 3 // ExportSRT
	a.refreshExportPreview()
	tt.Frame()
	if !strings.Contains(a.exportM.preview, "-->") {
		t.Fatalf("expected SRT preview to contain timestamp arrows, got %q", a.exportM.preview)
	}
	a.exportM.open = false
	tt.Frame()

	// Start transcription on untranscribed recording rec-3
	a.selectRecording("rec-3")
	tt.Frame()
	a.startTranscribe("rec-3", "sensevoice-small-int8")
	tt.Frame()
	if a.detail.Recording.Status != model.StatusReady || a.detail.ActiveTranscript == nil {
		t.Fatalf("expected rec-3 transcribed cleanly, got status=%s", a.detail.Recording.Status)
	}
}
