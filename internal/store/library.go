package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"

	"ting/internal/model"
)

const selectProjects = `SELECT p.id, p.name, p.created_at,
	(SELECT count(*) FROM recordings WHERE project_id = p.id) FROM projects p`

func scanProject(row scanner) (p model.Project, err error) {
	var created int64
	err = row.Scan(&p.ID, &p.Name, &created, &p.RecordingCount)
	p.CreatedAt = fromTimestamp(created)
	return p, notFound(err)
}

func (s *Store) Projects(ctx context.Context) ([]model.Project, error) {
	return queryList(ctx, s.db, scanProject, selectProjects+" ORDER BY p.rowid")
}

func (s *Store) CreateProject(ctx context.Context, name string) (model.Project, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "未命名项目"
	}
	now := timestamp()
	p := model.Project{ID: NewID(), Name: name, CreatedAt: fromTimestamp(now)}
	_, err := s.db.ExecContext(ctx, "INSERT INTO projects (id, name, created_at) VALUES (?, ?, ?)", p.ID, p.Name, now)
	return p, err
}

func (s *Store) RenameProject(ctx context.Context, id, name string) (p model.Project, err error) {
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		if name := strings.TrimSpace(name); name != "" {
			if _, err := tx.ExecContext(ctx, "UPDATE projects SET name = ? WHERE id = ?", name, id); err != nil {
				return err
			}
		}
		var err error
		p, err = scanProject(tx.QueryRowContext(ctx, selectProjects+" WHERE p.id = ?", id))
		return err
	})
	return p, err
}

func (s *Store) DeleteProject(ctx context.Context, id string) (ids []string, err error) {
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		if err := requireProject(ctx, tx, id); err != nil {
			return err
		}
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM projects").Scan(&count); err != nil {
			return err
		}
		if count == 1 {
			return model.ErrLastProject
		}
		ids, err = queryList(ctx, tx, func(row scanner) (id string, err error) {
			err = row.Scan(&id)
			return id, err
		}, "SELECT id FROM recordings WHERE project_id = ?", id)
		if err != nil {
			return err
		}
		return changed(tx.ExecContext(ctx, "DELETE FROM projects WHERE id = ?", id))
	})
	return ids, err
}

func requireProject(ctx context.Context, db reader, id string) error {
	var found string
	return notFound(db.QueryRowContext(ctx, "SELECT id FROM projects WHERE id = ?", id).Scan(&found))
}

const selectRecording = `SELECT id, project_id, title, source_path, audio_path, duration_ms, sample_rate,
	waveform_json, status, coalesce(active_transcript_id, ''), note, last_error, created_at, updated_at
	FROM recordings WHERE id = ?`

func scanRecording(row scanner) (r model.Recording, err error) {
	var waveform string
	var created, updated int64
	if err := row.Scan(&r.ID, &r.ProjectID, &r.Title, &r.SourcePath, &r.AudioPath, &r.DurationMs, &r.SampleRate,
		&waveform, &r.Status, &r.ActiveTranscriptID, &r.Note, &r.LastError, &created, &updated); err != nil {
		return r, notFound(err)
	}
	r.CreatedAt, r.UpdatedAt = fromTimestamp(created), fromTimestamp(updated)
	err = json.Unmarshal([]byte(waveform), &r.Waveform)
	return r, err
}

func (s *Store) GetRecording(ctx context.Context, id string) (model.Recording, error) {
	return scanRecording(s.db.QueryRowContext(ctx, selectRecording, id))
}

func (s *Store) Recording(ctx context.Context, id string) (detail model.RecordingDetail, err error) {
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		detail.Recording, err = scanRecording(tx.QueryRowContext(ctx, selectRecording, id))
		if err != nil {
			return err
		}
		detail.Transcripts, err = queryList(ctx, tx, scanTranscript,
			selectTranscripts+" WHERE t.recording_id = ? ORDER BY t.rowid DESC", id)
		if err != nil {
			return err
		}
		if active := detail.Recording.ActiveTranscriptID; active != "" {
			transcript, err := readTranscript(ctx, tx, active)
			if err != nil {
				return err
			}
			detail.ActiveTranscript = &transcript
		}
		return nil
	})
	return detail, err
}

func (s *Store) Recordings(ctx context.Context, f model.RecordingFilter) ([]model.RecordingSummary, error) {
	type record struct {
		model.RecordingSummary
		note string
	}
	query := `SELECT r.id, r.project_id, r.title, r.duration_ms, r.status,
		coalesce(r.active_transcript_id, ''), coalesce(t.model_name, ''),
		(SELECT count(*) FROM transcripts WHERE recording_id = r.id),
		r.last_error, r.created_at, r.updated_at, r.note
		FROM recordings r LEFT JOIN transcripts t ON t.id = r.active_transcript_id`
	var args []any
	if f.ProjectID != "" {
		query += " WHERE r.project_id = ?"
		args = append(args, f.ProjectID)
	}
	rows, err := queryList(ctx, s.db, func(row scanner) (r record, err error) {
		var created, updated int64
		err = row.Scan(&r.ID, &r.ProjectID, &r.Title, &r.DurationMs, &r.Status, &r.ActiveTranscriptID,
			&r.ActiveModelName, &r.TranscriptCount, &r.LastError, &created, &updated, &r.note)
		r.CreatedAt, r.UpdatedAt = fromTimestamp(created), fromTimestamp(updated)
		return r, err
	}, query+" ORDER BY r.rowid DESC", args...)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(f.Query))
	var out []model.RecordingSummary
	for _, r := range rows {
		if len(f.Status) > 0 && !slices.Contains(f.Status, r.Status) {
			continue
		}
		if !matches(r.Title, r.note, q) {
			continue
		}
		out = append(out, r.RecordingSummary)
	}
	return out, nil
}

func matches(text, note, query string) bool {
	return strings.Contains(strings.ToLower(text), query) || strings.Contains(strings.ToLower(note), query)
}

func (s *Store) CreateImports(ctx context.Context, projectID string, records []model.RecordingSummary, paths []string) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		if projectID == "" {
			err := tx.QueryRowContext(ctx, "SELECT id FROM projects ORDER BY rowid LIMIT 1").Scan(&projectID)
			if err != nil {
				return notFound(err)
			}
		} else if err := requireProject(ctx, tx, projectID); err != nil {
			return err
		}
		for i := range records {
			r := &records[i]
			now := timestamp()
			_, err := tx.ExecContext(ctx, `INSERT INTO recordings
				(id, project_id, title, source_path, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				r.ID, projectID, r.Title, paths[i], model.StatusImporting, now, now)
			if err != nil {
				return err
			}
			r.ProjectID, r.Status = projectID, model.StatusImporting
			r.CreatedAt, r.UpdatedAt = fromTimestamp(now), fromTimestamp(now)
		}
		return nil
	})
}

func (s *Store) FinishImport(ctx context.Context, id, path string, duration int64, rate int, waveform []float32, message string) error {
	status := model.StatusImported
	if message != "" {
		status = model.StatusFailed
	}
	payload, err := json.Marshal(waveform)
	if err != nil {
		return err
	}
	return changed(s.db.ExecContext(ctx, `UPDATE recordings SET audio_path = ?, duration_ms = ?, sample_rate = ?,
		waveform_json = ?, status = ?, last_error = ?, updated_at = ? WHERE id = ?`,
		path, duration, rate, string(payload), status, message, timestamp(), id))
}

func (s *Store) DeleteRecording(ctx context.Context, id string) error {
	return changed(s.db.ExecContext(ctx, "DELETE FROM recordings WHERE id = ?", id))
}
