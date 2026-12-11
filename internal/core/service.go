// Package core implements Ting's local library, jobs, and exports.
package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"ting/internal/media"
	"ting/internal/model"
	"ting/internal/runner"
	"ting/internal/store"
)

type Options struct {
	DataDir          string
	WorkersDir       string
	ModelsDir        string
	AudioDecoder     string
	Runner           runner.Backend
	MaxImportWorkers int
}

type Service struct {
	store      *store.Store
	backend    runner.Backend
	registry   model.ModelRegistry
	workersDir string
	modelsDir  string
	audioDir   string
	audioDecoder string

	mu        sync.Mutex
	tasks     []*task
	pending   []*task
	running   map[model.JobKind]int
	limits    map[model.JobKind]int
	active    int
	idle      chan struct{}
	closed    bool
	closeOnce sync.Once
	closeErr  error
	subs      map[*subscription]struct{}
	exportMu  sync.Mutex
}

var _ model.Service = (*Service)(nil)

var errClosed = errors.New("ting: service closed")

func Open(opts Options) (*Service, error) {
	if opts.DataDir == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			return nil, err
		}
		opts.DataDir = filepath.Join(config, "Ting")
	}
	dataDir, err := filepath.Abs(opts.DataDir)
	if err != nil {
		return nil, err
	}
	if opts.ModelsDir == "" {
		opts.ModelsDir = filepath.Join(dataDir, "models")
	}
	modelsDir, err := filepath.Abs(opts.ModelsDir)
	if err != nil {
		return nil, err
	}
	workersDir, err := findWorkersDir(opts.WorkersDir)
	if err != nil {
		return nil, err
	}
	registry, err := runner.LoadRegistry(filepath.Join(workersDir, "models.json"))
	if err != nil {
		return nil, fmt.Errorf("加载模型列表: %w", err)
	}
	if opts.Runner == nil {
		opts.Runner = runner.Worker{WorkersDir: workersDir}
	}
	if opts.MaxImportWorkers <= 0 {
		opts.MaxImportWorkers = 2
	}
	audioDir := filepath.Join(dataDir, "audio")
	for _, dir := range []string{audioDir, modelsDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	media.SweepTemp(audioDir)
	db, err := store.Open(filepath.Join(dataDir, "ting.db"))
	if err != nil {
		return nil, fmt.Errorf("打开听录数据库: %w", err)
	}
	idle := make(chan struct{})
	close(idle)
	return &Service{
		store: db, backend: opts.Runner, registry: registry, workersDir: workersDir, audioDir: audioDir,
		modelsDir: modelsDir, audioDecoder: opts.AudioDecoder, idle: idle,
		running: make(map[model.JobKind]int), subs: make(map[*subscription]struct{}),
		limits: map[model.JobKind]int{model.JobImport: opts.MaxImportWorkers, model.JobTranscribe: 1, model.JobDownload: 1},
	}, nil
}

func findWorkersDir(override string) (string, error) {
	if override != "" {
		return filepath.Abs(override)
	}
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, "..", "Resources"), filepath.Join(dir, "workers"))
	}
	candidates = append(candidates, "workers")
	for _, dir := range candidates {
		if stat, err := os.Stat(filepath.Join(dir, "models.json")); err == nil && stat.Mode().IsRegular() {
			return filepath.Abs(dir)
		}
	}
	return "", fmt.Errorf("找不到 workers/models.json")
}

func (s *Service) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		for _, task := range s.tasks {
			if task.isActive() {
				s.cancelLocked(task)
			}
		}
		for sub := range s.subs {
			sub.stop()
			delete(s.subs, sub)
		}
		s.mu.Unlock()
		_ = s.WaitIdle(context.Background())
		s.closeErr = s.store.Close()
	})
	return s.closeErr
}

func (s *Service) Projects(ctx context.Context) ([]model.Project, error) {
	return s.store.Projects(ctx)
}

func (s *Service) CreateProject(ctx context.Context, name string) (model.Project, error) {
	project, err := s.store.CreateProject(ctx, name)
	if err == nil {
		s.emit(model.Event{Kind: model.EventRecordingsChanged})
	}
	return project, err
}

func (s *Service) RenameProject(ctx context.Context, id, name string) (model.Project, error) {
	project, err := s.store.RenameProject(ctx, id, name)
	if err == nil {
		s.emit(model.Event{Kind: model.EventRecordingsChanged})
	}
	return project, err
}

func (s *Service) DeleteProject(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids, err := s.store.DeleteProject(ctx, id)
	if err != nil {
		return err
	}
	var cleanupErr error
	for _, recordingID := range ids {
		cleanupErr = errors.Join(cleanupErr, s.removeRecordingLocked(recordingID))
	}
	s.emitLocked(model.Event{Kind: model.EventRecordingsChanged})
	return cleanupErr
}

func (s *Service) Recordings(ctx context.Context, filter model.RecordingFilter) ([]model.RecordingSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	recordings, err := s.store.Recordings(ctx, filter)
	if err != nil {
		return nil, err
	}
	progress := make(map[string]int)
	for _, task := range s.tasks {
		if task.isActive() && task.job.RecordingID != "" {
			progress[task.job.RecordingID] = task.job.Progress
		}
	}
	for i := range recordings {
		recordings[i].Progress = progress[recordings[i].ID]
	}
	return recordings, nil
}

func (s *Service) Recording(ctx context.Context, id string) (model.RecordingDetail, error) {
	return s.store.Recording(ctx, id)
}

func (s *Service) UpdateRecording(ctx context.Context, id string, patch model.RecordingPatch) (model.Recording, error) {
	rec, err := s.store.UpdateRecording(ctx, id, patch)
	if err == nil {
		s.emit(model.Event{Kind: model.EventRecordingsChanged, RecordingID: id})
	}
	return rec, err
}

func (s *Service) DeleteRecording(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.store.DeleteRecording(ctx, id); err != nil {
		return err
	}
	err := s.removeRecordingLocked(id)
	s.emitLocked(model.Event{Kind: model.EventRecordingsChanged, RecordingID: id})
	return err
}

func (s *Service) removeRecordingLocked(id string) error {
	for _, task := range s.tasks {
		if task.job.RecordingID == id && task.isActive() {
			s.cancelLocked(task)
		}
	}
	return removeFile(s.audioPath(id))
}

func removeFile(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s *Service) audioPath(id string) string {
	return filepath.Join(s.audioDir, id+".wav")
}

func (s *Service) Transcript(ctx context.Context, id string) (model.TranscriptDetail, error) {
	return s.store.Transcript(ctx, id)
}

func (s *Service) SetActiveTranscript(ctx context.Context, recordingID, transcriptID string) error {
	if err := s.store.SetActiveTranscript(ctx, recordingID, transcriptID); err != nil {
		return err
	}
	s.emit(model.Event{Kind: model.EventRecordingsChanged, RecordingID: recordingID})
	s.emit(model.Event{Kind: model.EventTranscriptUpdated, RecordingID: recordingID, TranscriptID: transcriptID})
	return nil
}

func (s *Service) DeleteTranscript(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, task := range s.tasks {
		if task.job.TranscriptID == id && task.isActive() {
			// Cancellation finalizes the recording's state before removal.
			return model.ErrJobAlreadyActive
		}
	}
	recordingID, err := s.store.DeleteTranscript(ctx, id)
	if err == nil {
		s.emitLocked(model.Event{Kind: model.EventRecordingsChanged, RecordingID: recordingID})
		s.emitLocked(model.Event{Kind: model.EventTranscriptUpdated, RecordingID: recordingID, TranscriptID: id})
	}
	return err
}

func (s *Service) UpdateSegment(ctx context.Context, id string, patch model.SegmentPatch) (model.Segment, error) {
	seg, recordingID, err := s.store.UpdateSegment(ctx, id, patch)
	if err == nil {
		s.emit(model.Event{Kind: model.EventTranscriptUpdated, RecordingID: recordingID, TranscriptID: seg.TranscriptID})
	}
	return seg, err
}

func (s *Service) Undo(ctx context.Context, recordingID string) (string, error) {
	return s.replayEdit(ctx, recordingID, false)
}

func (s *Service) Redo(ctx context.Context, recordingID string) (string, error) {
	return s.replayEdit(ctx, recordingID, true)
}

func (s *Service) replayEdit(ctx context.Context, recordingID string, redo bool) (string, error) {
	label, transcriptID, err := s.store.ReplayEdit(ctx, recordingID, redo)
	if err == nil && label != "" {
		if transcriptID == "" {
			s.emit(model.Event{Kind: model.EventRecordingsChanged, RecordingID: recordingID})
		} else {
			s.emit(model.Event{Kind: model.EventTranscriptUpdated, RecordingID: recordingID, TranscriptID: transcriptID})
		}
	}
	return label, err
}

func (s *Service) Search(ctx context.Context, projectID, query string) ([]model.SearchHit, error) {
	return s.store.Search(ctx, projectID, query)
}

func (s *Service) Environment(ctx context.Context) (model.EnvStatus, error) {
	return runner.CheckEnv(ctx, s.workersDir, s.modelsDir, s.audioDecoder)
}

func (s *Service) modelSpec(id string) (model.ModelSpec, error) {
	for _, spec := range s.registry.Models {
		if spec.ID == id {
			spec.Languages = slices.Clone(spec.Languages)
			spec.Assets = slices.Clone(spec.Assets)
			for i := range spec.Assets {
				spec.Assets[i].CheckFiles = slices.Clone(spec.Assets[i].CheckFiles)
			}
			return spec, nil
		}
	}
	return model.ModelSpec{}, model.ErrNotFound
}
