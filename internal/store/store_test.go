package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"ting/internal/model"
)

func TestPersistentHistoryAndActiveSearch(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "ting 空间?.db")
	s, err := Open(path)
	must(t, err)
	t.Cleanup(func() { s.Close() })

	var wal string
	var foreignKeys, busyTimeout, version int
	must(t, s.db.QueryRow("PRAGMA journal_mode").Scan(&wal))
	must(t, s.db.QueryRow("PRAGMA foreign_keys").Scan(&foreignKeys))
	must(t, s.db.QueryRow("PRAGMA busy_timeout").Scan(&busyTimeout))
	must(t, s.db.QueryRow("PRAGMA user_version").Scan(&version))
	if wal != "wal" || foreignKeys != 1 || busyTimeout != 5000 || version != 1 {
		t.Fatalf("unexpected SQLite configuration: %s %d %d %d", wal, foreignKeys, busyTimeout, version)
	}
	projects, err := s.Projects(ctx)
	must(t, err)
	if len(projects) != 1 || projects[0].Name != "默认调研" {
		t.Fatalf("unexpected default project: %+v", projects)
	}
	if _, err := s.DeleteProject(ctx, projects[0].ID); !errors.Is(err, model.ErrLastProject) {
		t.Fatalf("expected last-project protection, got %v", err)
	}
	other, err := s.CreateProject(ctx, "商户访谈")
	must(t, err)
	rec := model.RecordingSummary{ID: NewID(), Title: "街访"}
	must(t, s.CreateImports(ctx, "", []model.RecordingSummary{rec}, []string{"/source.wav"}))
	must(t, s.FinishImport(ctx, rec.ID, "/audio.wav", 1000, 16000, []float32{0.2, 1}, ""))
	for _, id := range []string{"first", "second"} {
		must(t, s.QueueTranscript(ctx, id, rec.ID, model.ModelSpec{ID: id}))
		must(t, s.AppendSegment(ctx, id, model.WorkerEvent{Seq: 1, Text: "原稿 " + id}))
		must(t, s.FinishTranscript(ctx, id, rec.ID, model.TranscriptDone, 50, ""))
	}
	must(t, s.SetActiveTranscript(ctx, rec.ID, "first"))
	first, err := s.Transcript(ctx, "first")
	must(t, err)
	segID := first.Segments[0].ID
	_, _, err = s.UpdateSegment(ctx, segID, model.SegmentPatch{
		EditedText: new("修订 ÄBCD 100%_"), Note: new("社区"),
	})
	must(t, err)
	_, _, err = s.UpdateSegment(ctx, segID, model.SegmentPatch{Highlighted: new(true)})
	must(t, err)
	_, err = s.UpdateRecording(ctx, rec.ID, model.RecordingPatch{ProjectID: &other.ID, Note: new("录音笔记")})
	must(t, err)
	for _, query := range []string{"äbcd", "%_", "社区"} {
		hits, err := s.Search(ctx, other.ID, query)
		must(t, err)
		if len(hits) != 1 || hits[0].Text != "修订 ÄBCD 100%_" {
			t.Fatalf("unexpected search results for %q: %+v", query, hits)
		}
	}
	for _, query := range []string{"原稿", "second", "___"} {
		hits, err := s.Search(ctx, "", query)
		must(t, err)
		if len(hits) != 0 {
			t.Fatalf("unexpected search results for %q: %+v", query, hits)
		}
	}
	must(t, s.Close())
	s, err = Open(path)
	must(t, err)
	for _, action := range []string{"修改录音信息", "切换重点标记", "修改句段内容"} {
		checkReplay(t, ctx, s, rec.ID, false, action)
	}
	checkReplay(t, ctx, s, rec.ID, true, "修改句段内容")
	detail, err := s.Recording(ctx, rec.ID)
	must(t, err)
	if detail.Recording.ProjectID != projects[0].ID || detail.Recording.DurationMs != 1000 || len(detail.Recording.Waveform) != 2 {
		t.Fatalf("unexpected persisted recording: %+v", detail.Recording)
	}
	seg, _, err := s.UpdateSegment(ctx, segID, model.SegmentPatch{EditedText: new("原稿 first")})
	must(t, err)
	if seg.EditedText != "" || seg.OriginalText != "原稿 first" {
		t.Fatalf("unexpected reverted segment: %+v", seg)
	}
	checkReplay(t, ctx, s, rec.ID, true, "")
	_, err = s.DeleteTranscript(ctx, "first")
	must(t, err)
	detail, err = s.Recording(ctx, rec.ID)
	must(t, err)
	if detail.ActiveTranscript == nil || detail.ActiveTranscript.Summary.ID != "second" {
		t.Fatalf("incorrect active transcript after deletion: %+v", detail)
	}
	checkReplay(t, ctx, s, rec.ID, false, "")
	_, err = s.UpdateRecording(ctx, rec.ID, model.RecordingPatch{ProjectID: &other.ID})
	must(t, err)
	_, err = s.DeleteProject(ctx, other.ID)
	must(t, err)
	if _, err := s.Transcript(ctx, "second"); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("project deletion did not cascade to transcript: %v", err)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func checkReplay(t *testing.T, ctx context.Context, s *Store, id string, redo bool, want string) {
	t.Helper()
	action, _, err := s.ReplayEdit(ctx, id, redo)
	must(t, err)
	if action != want {
		t.Fatalf("got action %q, want %q (redo=%t)", action, want, redo)
	}
}
