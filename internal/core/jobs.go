package core

import (
	"context"
	"errors"
	"slices"
	"time"

	"ting/internal/model"
	"ting/internal/store"
)

type task struct {
	job    model.Job
	ctx    context.Context
	cancel context.CancelFunc
	work   func(context.Context) error
	finish func(context.Context, model.JobState, string) error
}

func (task *task) isActive() bool {
	return task.job.State == model.JobQueued || task.job.State == model.JobRunning
}

func newTask(job model.Job) *task {
	job.ID = store.NewID()
	job.State = model.JobQueued
	job.Stage = "等待中"
	// The request context governs enqueueing. Accepted jobs are owned by the
	// service and stopped explicitly via CancelJob or Close.
	ctx, cancel := context.WithCancel(context.Background())
	return &task{job: job, ctx: ctx, cancel: cancel}
}

func (s *Service) enqueueLocked(task *task) {
	if s.active == 0 {
		s.idle = make(chan struct{})
	}
	s.active++
	s.tasks = append(s.tasks, task)
	s.pending = append(s.pending, task)
	s.jobEventLocked(task)
}

func (s *Service) dispatchLocked() {
	if s.closed {
		return
	}
	for i := 0; i < len(s.pending); {
		task := s.pending[i]
		kind := task.job.Kind
		if s.running[kind] >= s.limits[kind] {
			i++
			continue
		}
		s.pending = slices.Delete(s.pending, i, i+1)
		s.running[kind]++
		task.job.State = model.JobRunning
		task.job.Stage = "处理中"
		task.job.StartedAt = time.Now()
		s.jobEventLocked(task)
		go s.run(task)
	}
}

func (s *Service) run(task *task) {
	err := task.work(task.ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running[task.job.Kind]--
	s.finishLocked(task, err)
	s.dispatchLocked()
}

func (s *Service) finishLocked(task *task, workErr error) {
	state, message := model.JobDone, ""
	switch {
	case task.ctx.Err() != nil:
		state = model.JobCanceled
	case workErr != nil:
		state, message = model.JobFailed, workErr.Error()
	}
	if task.finish != nil {
		if err := task.finish(context.Background(), state, message); err != nil &&
			!(state == model.JobCanceled && errors.Is(err, model.ErrNotFound)) {
			state = model.JobFailed
			message = errors.Join(workErr, err).Error()
		}
	}
	task.cancel()
	now := time.Now()
	task.job.State, task.job.Error, task.job.FinishedAt = state, message, &now
	switch state {
	case model.JobDone:
		task.job.Stage, task.job.Progress = "已完成", 100
	case model.JobFailed:
		task.job.Stage = "失败"
	case model.JobCanceled:
		task.job.Stage = "已取消"
	}
	s.jobEventLocked(task)
	s.active--
	if s.active == 0 {
		close(s.idle)
	}
}

func (s *Service) progress(task *task, event model.WorkerEvent) {
	if event.Type != "progress" && event.Type != "status" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if task.ctx.Err() != nil {
		return
	}
	if event.Type == "progress" {
		percent := event.Percent
		if percent == 0 && event.Total > 0 {
			percent = int(100 * (float64(event.Done) / float64(event.Total)))
		}
		task.job.Progress = min(100, max(task.job.Progress, percent))
	}
	if event.Message != "" {
		task.job.Stage = event.Message
	} else if event.Stage != "" {
		task.job.Stage = event.Stage
	}
	s.jobEventLocked(task)
}

func (s *Service) jobEventLocked(task *task) {
	job := task.job
	s.emitLocked(model.Event{Kind: model.EventJobUpdated, JobID: job.ID, RecordingID: job.RecordingID, TranscriptID: job.TranscriptID, ModelID: job.ModelID})
}

func (s *Service) cancelLocked(task *task) {
	task.cancel()
	if task.job.State == model.JobQueued {
		i := slices.Index(s.pending, task)
		s.pending = slices.Delete(s.pending, i, i+1)
		s.finishLocked(task, nil)
	}
}

func (s *Service) CancelJob(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, task := range s.tasks {
		if task.job.ID == id {
			if task.isActive() {
				s.cancelLocked(task)
			}
			return nil
		}
	}
	return model.ErrNotFound
}

func (s *Service) Jobs(ctx context.Context) ([]model.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	jobs := make([]model.Job, 0, len(s.tasks))
	for i := len(s.tasks) - 1; i >= 0; i-- {
		job := s.tasks[i].job
		if job.FinishedAt != nil {
			finished := *job.FinishedAt
			job.FinishedAt = &finished
		}
		jobs = append(jobs, job)
	}
	return jobs, nil
}

// WaitIdle waits until all accepted jobs have completed their database updates.
func (s *Service) WaitIdle(ctx context.Context) error {
	for {
		s.mu.Lock()
		idle, active := s.idle, s.active
		s.mu.Unlock()
		if active == 0 {
			return nil
		}
		select {
		case <-idle:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
