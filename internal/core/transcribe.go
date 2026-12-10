package core

import (
	"context"
	"fmt"
	"os"

	"ting/internal/model"
	"ting/internal/runner"
	"ting/internal/store"
)

// StartTranscribe requires a finished import. A previous ASR failure can be
// retried if the managed WAV still exists.
func (s *Service) StartTranscribe(ctx context.Context, recordingID, modelID string) (model.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return model.Job{}, errClosed
	}
	recording, err := s.store.GetRecording(ctx, recordingID)
	if err != nil {
		return model.Job{}, err
	}
	for _, t := range s.tasks {
		if t.job.RecordingID == recordingID && t.job.Kind == model.JobTranscribe && t.isActive() {
			return model.Job{}, model.ErrJobAlreadyActive
		}
	}
	if recording.Status == model.StatusImporting || recording.AudioPath == "" {
		return model.Job{}, model.ErrAudioNotReady
	}
	info, err := os.Stat(recording.AudioPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return model.Job{}, model.ErrAudioNotReady
	}
	spec, err := s.modelSpec(modelID)
	if err != nil {
		return model.Job{}, model.ErrModelNotReady
	}
	installation, err := runner.ModelStatus(spec, s.modelsDir)
	if err != nil {
		return model.Job{}, err
	}
	if !installation.Installed {
		return model.Job{}, model.ErrModelNotReady
	}
	transcriptID := store.NewID()
	if err := s.store.QueueTranscript(ctx, transcriptID, recordingID, spec); err != nil {
		return model.Job{}, err
	}
	t := s.transcriptionTask(recording, spec, transcriptID)
	s.enqueueLocked(t)
	s.emitLocked(model.Event{Kind: model.EventRecordingsChanged, RecordingID: recordingID})
	s.emitLocked(model.Event{Kind: model.EventTranscriptUpdated, RecordingID: recordingID, TranscriptID: transcriptID})
	job := t.job
	s.dispatchLocked()
	return job, nil
}

func (s *Service) transcriptionTask(recording model.Recording, spec model.ModelSpec, transcriptID string) *task {
	t := newTask(model.Job{Kind: model.JobTranscribe, Title: "转写 " + recording.Title,
		RecordingID: recording.ID, TranscriptID: transcriptID, ModelID: spec.ID})
	transcriptEvent := model.Event{Kind: model.EventTranscriptUpdated, RecordingID: recording.ID, TranscriptID: transcriptID}
	recordingEvent := model.Event{Kind: model.EventRecordingsChanged, RecordingID: recording.ID}
	var elapsed int64
	t.work = func(ctx context.Context) error {
		if err := s.store.BeginTranscript(ctx, recording.ID); err != nil {
			return err
		}
		s.emit(recordingEvent)
		workerCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		var eventErr error
		done := false
		err := s.backend.Transcribe(workerCtx, recording.AudioPath, spec.ID, s.modelsDir, func(event model.WorkerEvent) {
			if workerCtx.Err() != nil {
				return
			}
			switch event.Type {
			case "segment":
				eventErr = s.store.AppendSegment(workerCtx, transcriptID, event)
				if eventErr == nil {
					s.emit(transcriptEvent)
				}
			case "done":
				done, elapsed = true, event.ElapsedMs
			case "error":
				eventErr = fmt.Errorf("转写失败 (%s): %s", event.Code, event.Message)
			default:
				s.progress(t, event)
			}
			if eventErr != nil {
				cancel()
			}
		})
		if eventErr != nil {
			return eventErr
		}
		if err != nil {
			return err
		}
		if !done {
			return fmt.Errorf("转写 worker 未报告完成")
		}
		return nil
	}
	t.finish = func(ctx context.Context, state model.JobState, message string) error {
		status := model.TranscriptDone
		switch state {
		case model.JobCanceled:
			status = model.TranscriptCanceled
		case model.JobFailed:
			status = model.TranscriptFailed
		}
		err := s.store.FinishTranscript(ctx, transcriptID, recording.ID, status, elapsed, message)
		s.emitLocked(transcriptEvent)
		s.emitLocked(recordingEvent)
		return err
	}
	return t
}
