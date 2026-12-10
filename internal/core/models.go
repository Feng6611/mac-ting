package core

import (
	"context"
	"fmt"

	"ting/internal/model"
	"ting/internal/runner"
)

func (s *Service) Models(ctx context.Context) ([]model.ModelInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	infos := make([]model.ModelInfo, 0, len(s.registry.Models))
	for _, registered := range s.registry.Models {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		spec, err := s.modelSpec(registered.ID)
		if err != nil {
			return nil, err
		}
		info, err := runner.ModelStatus(spec, s.modelsDir)
		if err != nil {
			return nil, err
		}
		for _, task := range s.tasks {
			if task.job.Kind == model.JobDownload && task.job.ModelID == spec.ID && task.isActive() {
				info.Downloading, info.Progress = true, task.job.Progress
				break
			}
		}
		infos = append(infos, info)
	}
	return infos, nil
}

func (s *Service) DownloadModel(ctx context.Context, modelID, mirrorPrefix string) (model.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return model.Job{}, err
	}
	if s.closed {
		return model.Job{}, errClosed
	}
	spec, err := s.modelSpec(modelID)
	if err != nil {
		return model.Job{}, err
	}
	for _, task := range s.tasks {
		if task.job.Kind == model.JobDownload && task.job.ModelID == modelID && task.isActive() {
			return model.Job{}, model.ErrJobAlreadyActive
		}
	}
	t := newTask(model.Job{Kind: model.JobDownload, Title: "下载 " + spec.Name, ModelID: modelID})
	t.work = func(ctx context.Context) error {
		if err := s.backend.Download(ctx, modelID, s.modelsDir, mirrorPrefix, func(event model.WorkerEvent) {
			s.progress(t, event)
		}); err != nil {
			return err
		}
		info, err := runner.ModelStatus(spec, s.modelsDir)
		if err != nil {
			return err
		}
		if !info.Installed {
			return fmt.Errorf("下载后模型文件不完整: %s", spec.Name)
		}
		return nil
	}
	t.finish = func(context.Context, model.JobState, string) error {
		s.emitLocked(model.Event{Kind: model.EventModelsChanged, ModelID: modelID})
		return nil
	}
	s.enqueueLocked(t)
	s.emitLocked(model.Event{Kind: model.EventModelsChanged, ModelID: modelID})
	job := t.job
	s.dispatchLocked()
	return job, nil
}

func (s *Service) DeleteModel(ctx context.Context, modelID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.closed {
		return errClosed
	}
	spec, err := s.modelSpec(modelID)
	if err != nil {
		return err
	}
	for _, task := range s.tasks {
		if task.job.ModelID == modelID && task.isActive() {
			return model.ErrJobAlreadyActive
		}
	}
	if err := runner.DeleteModel(spec, s.modelsDir, s.registry.Models...); err != nil {
		return err
	}
	s.emitLocked(model.Event{Kind: model.EventModelsChanged, ModelID: modelID})
	return nil
}
