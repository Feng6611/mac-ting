package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"ting/internal/model"
)

type edit struct {
	Recording *model.RecordingPatch `json:"recording,omitempty"`
	Segment   *model.Segment        `json:"segment,omitempty"`
}

func (s *Store) UpdateRecording(ctx context.Context, id string, patch model.RecordingPatch) (rec model.Recording, err error) {
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		r, err := scanRecording(tx.QueryRowContext(ctx, selectRecording, id))
		if err != nil {
			return err
		}
		rec = r
		var before, after model.RecordingPatch
		if patch.Title != nil {
			title := strings.TrimSpace(*patch.Title)
			if title != "" && title != r.Title {
				before.Title, after.Title = &r.Title, &title
			}
		}
		if patch.ProjectID != nil && *patch.ProjectID != r.ProjectID {
			if err := requireProject(ctx, tx, *patch.ProjectID); err != nil {
				return err
			}
			before.ProjectID, after.ProjectID = &r.ProjectID, patch.ProjectID
		}
		if patch.Note != nil && *patch.Note != r.Note {
			before.Note, after.Note = &r.Note, patch.Note
		}
		if patch.Status != nil && *patch.Status != r.Status {
			before.Status, after.Status = &r.Status, patch.Status
		}
		if after == (model.RecordingPatch{}) {
			return nil
		}
		if err := applyRecordingEdit(ctx, tx, id, after); err != nil {
			return err
		}
		if err := saveEdit(ctx, tx, id, "", "修改录音信息", edit{Recording: &before}, edit{Recording: &after}); err != nil {
			return err
		}
		rec, err = scanRecording(tx.QueryRowContext(ctx, selectRecording, id))
		return err
	})
	return rec, err
}

func applyRecordingEdit(ctx context.Context, tx *sql.Tx, id string, patch model.RecordingPatch) error {
	// A project referenced by history may since have been deleted.
	if patch.ProjectID != nil {
		if err := requireProject(ctx, tx, *patch.ProjectID); err != nil {
			return err
		}
	}
	return changed(tx.ExecContext(ctx, `UPDATE recordings SET title = coalesce(?, title),
		project_id = coalesce(?, project_id), note = coalesce(?, note),
		status = coalesce(?, status), updated_at = ? WHERE id = ?`,
		patch.Title, patch.ProjectID, patch.Note, patch.Status, timestamp(), id))
}

func (s *Store) UpdateSegment(ctx context.Context, id string, patch model.SegmentPatch) (seg model.Segment, recordingID string, err error) {
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		before, err := scanSegment(tx.QueryRowContext(ctx, "SELECT "+segmentColumns+" FROM segments WHERE id = ?", id))
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, "SELECT recording_id FROM transcripts WHERE id = ?", before.TranscriptID).Scan(&recordingID); err != nil {
			return notFound(err)
		}
		seg = before
		if patch.EditedText != nil {
			seg.EditedText = *patch.EditedText
		}
		if patch.RevertText || seg.EditedText == seg.OriginalText {
			seg.EditedText = ""
		}
		if patch.Highlighted != nil {
			seg.Highlighted = *patch.Highlighted
		}
		if patch.Note != nil {
			seg.Note = *patch.Note
		}
		if seg == before {
			return nil
		}
		label := "修改句段内容"
		if seg.EditedText == before.EditedText && seg.Note == before.Note {
			label = "切换重点标记"
		}
		if err := applySegmentEdit(ctx, tx, seg); err != nil {
			return err
		}
		return saveEdit(ctx, tx, recordingID, seg.TranscriptID, label, edit{Segment: &before}, edit{Segment: &seg})
	})
	return seg, recordingID, err
}

func applySegmentEdit(ctx context.Context, tx *sql.Tx, seg model.Segment) error {
	return changed(tx.ExecContext(ctx, "UPDATE segments SET edited_text = ?, highlighted = ?, note = ? WHERE id = ?",
		seg.EditedText, seg.Highlighted, seg.Note, seg.ID))
}

func saveEdit(ctx context.Context, tx *sql.Tx, recordingID, transcriptID, label string, before, after edit) error {
	oldJSON, err := json.Marshal(before)
	if err != nil {
		return err
	}
	newJSON, err := json.Marshal(after)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM undo_log WHERE recording_id = ? AND undone = 1", recordingID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO undo_log (recording_id, transcript_id, action_label, before_json, after_json, created_at)
		VALUES (?, nullif(?, ''), ?, ?, ?, ?)`, recordingID, transcriptID, label, string(oldJSON), string(newJSON), timestamp())
	return err
}

func (s *Store) ReplayEdit(ctx context.Context, recordingID string, redo bool) (label, transcriptID string, err error) {
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		var exists string
		if err := tx.QueryRowContext(ctx, "SELECT id FROM recordings WHERE id = ?", recordingID).Scan(&exists); err != nil {
			return notFound(err)
		}
		query := "SELECT id, action_label, before_json FROM undo_log WHERE recording_id = ? AND undone = 0 ORDER BY id DESC LIMIT 1"
		if redo {
			query = "SELECT id, action_label, after_json FROM undo_log WHERE recording_id = ? AND undone = 1 ORDER BY id LIMIT 1"
		}
		var id int64
		var payload string
		err := tx.QueryRowContext(ctx, query, recordingID).Scan(&id, &label, &payload)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		var entry edit
		if err := json.Unmarshal([]byte(payload), &entry); err != nil {
			return err
		}
		switch {
		case entry.Segment != nil:
			transcriptID = entry.Segment.TranscriptID
			err = applySegmentEdit(ctx, tx, *entry.Segment)
		case entry.Recording != nil:
			err = applyRecordingEdit(ctx, tx, recordingID, *entry.Recording)
		}
		if err != nil {
			return err
		}
		return changed(tx.ExecContext(ctx, "UPDATE undo_log SET undone = ? WHERE id = ?", !redo, id))
	})
	return label, transcriptID, err
}
