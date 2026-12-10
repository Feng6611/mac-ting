package store

import (
	"context"
	"database/sql"
	"strings"

	"ting/internal/model"
)

const selectTranscripts = `SELECT t.id, t.recording_id, t.model_id, t.model_name, t.engine, t.status,
	(SELECT count(*) FROM segments WHERE transcript_id = t.id),
	(SELECT count(*) FROM segments WHERE transcript_id = t.id AND edited_text != ''),
	t.elapsed_ms, t.error, t.created_at FROM transcripts t`

const segmentColumns = "id, transcript_id, seq, start_ms, end_ms, original_text, edited_text, highlighted, note, speaker"

func scanTranscript(row scanner) (t model.TranscriptSummary, err error) {
	var created int64
	err = row.Scan(&t.ID, &t.RecordingID, &t.ModelID, &t.ModelName, &t.Engine, &t.Status,
		&t.SegmentCount, &t.EditedCount, &t.ElapsedMs, &t.Error, &created)
	t.CreatedAt = fromTimestamp(created)
	return t, notFound(err)
}

func scanSegment(row scanner) (seg model.Segment, err error) {
	err = row.Scan(&seg.ID, &seg.TranscriptID, &seg.Seq, &seg.StartMs, &seg.EndMs, &seg.OriginalText,
		&seg.EditedText, &seg.Highlighted, &seg.Note, &seg.Speaker)
	return seg, notFound(err)
}

func readTranscript(ctx context.Context, db reader, id string) (model.TranscriptDetail, error) {
	t, err := scanTranscript(db.QueryRowContext(ctx, selectTranscripts+" WHERE t.id = ?", id))
	if err != nil {
		return model.TranscriptDetail{}, err
	}
	segments, err := queryList(ctx, db, scanSegment, "SELECT "+segmentColumns+" FROM segments WHERE transcript_id = ? ORDER BY seq", id)
	return model.TranscriptDetail{Summary: t, Segments: segments}, err
}

func (s *Store) Transcript(ctx context.Context, id string) (detail model.TranscriptDetail, err error) {
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		detail, err = readTranscript(ctx, tx, id)
		return err
	})
	return detail, err
}

func (s *Store) SetActiveTranscript(ctx context.Context, recordingID, transcriptID string) error {
	return changed(s.db.ExecContext(ctx, `UPDATE recordings SET active_transcript_id = ?, updated_at = ?,
		status = CASE WHEN status IN (?, ?) AND
			(SELECT status FROM transcripts WHERE id = ?) = ? THEN ? ELSE status END
		WHERE id = ? AND EXISTS (SELECT 1 FROM transcripts WHERE id = ? AND recording_id = recordings.id)`,
		transcriptID, timestamp(), model.StatusImported, model.StatusFailed, transcriptID, model.TranscriptDone,
		model.StatusReady, recordingID, transcriptID))
}

func (s *Store) DeleteTranscript(ctx context.Context, id string) (recordingID string, err error) {
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		var active string
		err := tx.QueryRowContext(ctx, `SELECT r.id, coalesce(r.active_transcript_id, '')
			FROM recordings r JOIN transcripts t ON t.recording_id = r.id WHERE t.id = ?`, id).Scan(&recordingID, &active)
		if err != nil {
			return notFound(err)
		}
		if err := changed(tx.ExecContext(ctx, "DELETE FROM transcripts WHERE id = ?", id)); err != nil {
			return err
		}
		if active != id {
			return nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE recordings SET active_transcript_id = (
			SELECT id FROM transcripts WHERE recording_id = ? AND status = ? ORDER BY rowid DESC LIMIT 1),
			updated_at = ? WHERE id = ?`, recordingID, model.TranscriptDone, timestamp(), recordingID)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE recordings SET status = ?
			WHERE id = ? AND active_transcript_id IS NULL AND status IN (?, ?)`,
			model.StatusImported, recordingID, model.StatusReady, model.StatusReviewed)
		return err
	})
	return recordingID, err
}

func (s *Store) QueueTranscript(ctx context.Context, id, recordingID string, spec model.ModelSpec) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		if err := changed(tx.ExecContext(ctx, `UPDATE recordings SET
			status = CASE WHEN status = ? THEN status ELSE ? END, updated_at = ?, last_error = '' WHERE id = ?`,
			model.StatusReviewed, model.StatusQueued, timestamp(), recordingID)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO transcripts (id, recording_id, model_id, model_name, engine, status, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, id, recordingID, spec.ID, spec.Name, spec.Engine, model.TranscriptRunning, timestamp())
		return err
	})
}

func (s *Store) BeginTranscript(ctx context.Context, recordingID string) error {
	return changed(s.db.ExecContext(ctx, `UPDATE recordings SET
		status = CASE WHEN status = ? THEN status ELSE ? END, updated_at = ? WHERE id = ?`,
		model.StatusReviewed, model.StatusTranscribing, timestamp(), recordingID))
}

func (s *Store) AppendSegment(ctx context.Context, transcriptID string, event model.WorkerEvent) error {
	return changed(s.db.ExecContext(ctx, `INSERT INTO segments (id, transcript_id, seq, start_ms, end_ms, original_text)
		SELECT ?, id, ?, ?, ?, ? FROM transcripts WHERE id = ? AND status = ?`,
		NewID(), event.Seq, event.StartMs, event.EndMs, event.Text, transcriptID, model.TranscriptRunning))
}

func (s *Store) FinishTranscript(ctx context.Context, id, recordingID string, status model.TranscriptStatus, elapsed int64, message string) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		if err := changed(tx.ExecContext(ctx, `UPDATE transcripts SET status = ?, elapsed_ms = ?, error = ?
			WHERE id = ? AND recording_id = ? AND status = ?`, status, elapsed, message, id, recordingID, model.TranscriptRunning)); err != nil {
			return err
		}
		return finishRecordingTranscription(ctx, tx, recordingID, id, status, message)
	})
}

func finishRecordingTranscription(ctx context.Context, tx *sql.Tx, recordingID, id string, status model.TranscriptStatus, message string) error {
	if status == model.TranscriptDone {
		return changed(tx.ExecContext(ctx, `UPDATE recordings SET active_transcript_id = ?,
			status = CASE WHEN status = ? THEN status ELSE ? END, last_error = '', updated_at = ? WHERE id = ?`,
			id, model.StatusReviewed, model.StatusReady, timestamp(), recordingID))
	}
	return changed(tx.ExecContext(ctx, `UPDATE recordings SET status = CASE
		WHEN status = ? THEN status
		WHEN ? = ? THEN ?
		WHEN active_transcript_id IS NOT NULL THEN ? ELSE ? END,
		last_error = ?, updated_at = ? WHERE id = ?`,
		model.StatusReviewed, status, model.TranscriptFailed, model.StatusFailed,
		model.StatusReady, model.StatusImported, message, timestamp(), recordingID))
}

func (s *Store) Search(ctx context.Context, projectID, query string) ([]model.SearchHit, error) {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return nil, ctx.Err()
	}
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, r.title, r.project_id, s.transcript_id, s.id,
		s.start_ms, s.end_ms, CASE WHEN s.edited_text != '' THEN s.edited_text ELSE s.original_text END, s.note
		FROM recordings r JOIN segments s ON s.transcript_id = r.active_transcript_id
		WHERE (? = '' OR r.project_id = ?) ORDER BY r.rowid DESC, s.seq`, projectID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hits []model.SearchHit
	for rows.Next() {
		var hit model.SearchHit
		var note string
		if err := rows.Scan(&hit.RecordingID, &hit.RecordingTitle, &hit.ProjectID, &hit.TranscriptID,
			&hit.SegmentID, &hit.StartMs, &hit.EndMs, &hit.Text, &note); err != nil {
			return nil, err
		}
		if matches(hit.Text, note, query) {
			hits = append(hits, hit)
		}
	}
	return hits, rows.Err()
}

func (s *Store) TranscriptForExport(ctx context.Context, id string) (title string, detail model.TranscriptDetail, err error) {
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		detail, err = readTranscript(ctx, tx, id)
		if err != nil {
			return err
		}
		return notFound(tx.QueryRowContext(ctx, "SELECT title FROM recordings WHERE id = ?", detail.Summary.RecordingID).Scan(&title))
	})
	return title, detail, err
}
