package core

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"ting/internal/media"
	"ting/internal/model"
	"ting/internal/store"
)

func (s *Service) ImportFiles(ctx context.Context, projectID string, paths []string) ([]model.RecordingSummary, error) {
	files, err := expandMediaPaths(ctx, paths)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, model.ErrUnsupportedFile
	}
	records := make([]model.RecordingSummary, len(files))
	for i, path := range files {
		title := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		if title == "" {
			title = "新导入录音"
		}
		records[i] = model.RecordingSummary{ID: store.NewID(), Title: title}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errClosed
	}
	if err := s.store.CreateImports(ctx, projectID, records, files); err != nil {
		return nil, err
	}
	for i, record := range records {
		s.enqueueLocked(s.importTask(record, files[i]))
		s.emitLocked(model.Event{Kind: model.EventRecordingsChanged, RecordingID: record.ID})
	}
	s.dispatchLocked()
	return records, nil
}

func expandMediaPaths(ctx context.Context, paths []string) ([]string, error) {
	var files []string
	for _, input := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		path, err := filepath.Abs(input)
		if err != nil {
			return nil, err
		}
		stat, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if !stat.IsDir() {
			if stat.Mode().IsRegular() && model.IsSupportedMediaExt(filepath.Ext(path)) {
				files = append(files, path)
			}
			continue
		}
		dir, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, err
		}
		err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if entry.Type().IsRegular() && model.IsSupportedMediaExt(filepath.Ext(path)) {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, ctx.Err()
}

func (s *Service) importTask(record model.RecordingSummary, source string) *task {
	t := newTask(model.Job{Kind: model.JobImport, Title: "导入 " + record.Title, RecordingID: record.ID})
	destination := s.audioPath(record.ID)
	var info media.Info
	t.work = func(ctx context.Context) error {
		decoder, _ := media.FindDecoder(s.audioDecoder)
		var err error
		info, err = media.NormalizeToWAV(ctx, decoder, source, destination)
		return err
	}
	t.finish = func(ctx context.Context, state model.JobState, message string) error {
		path := destination
		if state != model.JobDone {
			info, path = media.Info{}, ""
			if state == model.JobCanceled {
				message = "导入已取消"
			}
		}
		err := s.store.FinishImport(ctx, record.ID, path, info.DurationMs, info.SampleRate, info.Waveform, message)
		if path == "" || err != nil {
			if cleanup := removeFile(destination); cleanup != nil {
				err = errors.Join(err, cleanup)
			}
		}
		s.emitLocked(model.Event{Kind: model.EventRecordingsChanged, RecordingID: record.ID})
		return err
	}
	return t
}
