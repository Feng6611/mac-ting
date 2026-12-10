// Package fake provides an in-memory model.Service preloaded with realistic
// Chinese field-research interviews and a playable synthetic WAV file so the
// native MyGo UI can be developed and tested without SQLite or local models.
package fake

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"ting/internal/model"
)

type undoEntry struct {
	label  string
	before func()
	after  func()
}

// Service is a thread-safe in-memory implementation of model.Service.
type Service struct {
	mu          sync.Mutex
	nextID      int
	tempDir     string
	sampleWAV   string
	projects    []model.Project
	recordings  map[string]*model.Recording
	recOrder    []string
	transcripts map[string]*model.TranscriptDetail
	recTrans    map[string][]string // recordingID -> transcriptIDs newest first
	models      []model.ModelInfo
	jobs        []model.Job
	undoStacks  map[string][]undoEntry
	redoStacks  map[string][]undoEntry
	subs        map[int]func(model.Event)
	nextSubID   int
}

// New creates a fake Service seeded with sample Chinese field-research data.
func New() *Service {
	dir, _ := os.MkdirTemp("", "ting-fake-*")
	wavPath := filepath.Join(dir, "sample-interview.wav")
	_ = writeToneWAV(wavPath, 16000, 32)

	now := time.Now()
	s := &Service{
		tempDir:     dir,
		sampleWAV:   wavPath,
		recordings:  make(map[string]*model.Recording),
		transcripts: make(map[string]*model.TranscriptDetail),
		recTrans:    make(map[string][]string),
		undoStacks:  make(map[string][]undoEntry),
		redoStacks:  make(map[string][]undoEntry),
		subs:        make(map[int]func(model.Event)),
	}

	s.projects = []model.Project{
		{ID: "proj-1", Name: "社区养老调研", CreatedAt: now.Add(-48 * time.Hour)},
		{ID: "proj-2", Name: "餐饮商户访谈", CreatedAt: now.Add(-24 * time.Hour)},
	}

	s.models = []model.ModelInfo{
		{
			Spec: model.ModelSpec{
				ID:          "sensevoice-small-int8",
				Name:        "SenseVoice-Small (推荐)",
				Engine:      "sherpa-onnx",
				Recognizer:  "sense-voice",
				Description: "速度极快，自带中文标点与数字规整，支持普通话/粤语/中英混读。",
				Recommended: true,
				Languages:   []string{"zh", "yue", "en"},
				IntelReady:  true,
				SizeMB:      230,
			},
			Installed: true,
			DiskBytes: 230 * 1024 * 1024,
		},
		{
			Spec: model.ModelSpec{
				ID:          "paraformer-zh-2024",
				Name:        "Paraformer-zh (中文精转 + 标点)",
				Engine:      "sherpa-onnx",
				Recognizer:  "paraformer",
				Description: "阿里工业级普通话模型，搭配 CT-Transformer 中文标点模型。",
				Languages:   []string{"zh", "en"},
				IntelReady:  true,
				SizeMB:      380,
			},
			Installed: true,
			DiskBytes: 380 * 1024 * 1024,
		},
		{
			Spec: model.ModelSpec{
				ID:          "paraformer-zh-small",
				Name:        "Paraformer-zh Small (轻量极速)",
				Engine:      "sherpa-onnx",
				Recognizer:  "paraformer",
				Description: "体积小、内存占用极低，适合老款 Intel Mac 快速批量出初稿。",
				Languages:   []string{"zh"},
				IntelReady:  true,
				SizeMB:      210,
			},
			Installed: false,
		},
	}

	wf1 := makeSampleWaveform(200, 1.0)
	wf2 := makeSampleWaveform(200, 1.7)
	wf3 := makeSampleWaveform(200, 2.3)

	rec1 := &model.Recording{
		ID:                 "rec-1",
		ProjectID:          "proj-1",
		Title:              "01_张阿姨访谈_社区食堂配餐需求",
		SourcePath:         "/Users/demo/调研录音/01_张阿姨访谈_社区食堂配餐需求.m4a",
		AudioPath:          wavPath,
		DurationMs:         32000,
		SampleRate:         16000,
		Waveform:           wf1,
		Status:             model.StatusReady,
		ActiveTranscriptID: "tr-1a",
		Note:               "受访者 68 岁，独居，重点关注午间送餐时效与低盐菜单。",
		CreatedAt:          now.Add(-6 * time.Hour),
		UpdatedAt:          now.Add(-2 * time.Hour),
	}
	rec2 := &model.Recording{
		ID:                 "rec-2",
		ProjectID:          "proj-1",
		Title:              "02_居委会李主任_日间照料中心现状",
		SourcePath:         "/Users/demo/调研录音/02_居委会李主任_日间照料中心现状.mp3",
		AudioPath:          wavPath,
		DurationMs:         32000,
		SampleRate:         16000,
		Waveform:           wf2,
		Status:             model.StatusReviewed,
		ActiveTranscriptID: "tr-2a",
		Note:               "已完成人工校对，准备导出进访谈纪要。",
		CreatedAt:          now.Add(-5 * time.Hour),
		UpdatedAt:          now.Add(-1 * time.Hour),
	}
	rec3 := &model.Recording{
		ID:         "rec-3",
		ProjectID:  "proj-2",
		Title:      "03_老街面馆老板_午市翻台与外卖抽成",
		SourcePath: "/Users/demo/调研录音/03_老街面馆老板_午市翻台与外卖抽成.m4a",
		AudioPath:  wavPath,
		DurationMs: 32000,
		SampleRate: 16000,
		Waveform:   wf3,
		Status:     model.StatusImported,
		CreatedAt:  now.Add(-30 * time.Minute),
		UpdatedAt:  now.Add(-30 * time.Minute),
	}

	for _, r := range []*model.Recording{rec1, rec2, rec3} {
		s.recordings[r.ID] = r
		s.recOrder = append(s.recOrder, r.ID)
	}

	tr1a := &model.TranscriptDetail{
		Summary: model.TranscriptSummary{
			ID:           "tr-1a",
			RecordingID:  "rec-1",
			ModelID:      "sensevoice-small-int8",
			ModelName:    "SenseVoice-Small (推荐)",
			Engine:       "sherpa-onnx",
			Status:       model.TranscriptDone,
			SegmentCount: 5,
			EditedCount:  1,
			ElapsedMs:    1820,
			CreatedAt:    now.Add(-3 * time.Hour),
		},
		Segments: []model.Segment{
			{ID: "seg-1-1", TranscriptID: "tr-1a", Seq: 1, StartMs: 0, EndMs: 6200, OriginalText: "我们这个小区老年人挺多的，中午自己做饭其实特别不方便，买菜提上五楼太费劲了。", Highlighted: true, Note: "核心痛点：无电梯老旧小区买菜难"},
			{ID: "seg-1-2", TranscriptID: "tr-1a", Seq: 2, StartMs: 6200, EndMs: 12800, OriginalText: "社区食堂刚开那会儿我去吃过两回，菜量还行，就是十一点半以后去基本只剩咸菜和炖豆腐了。", EditedText: "社区食堂刚开那会儿我去吃过两回，菜量还行，就是十一点半以后去基本只剩咸口菜和炖豆腐了。"},
			{ID: "seg-1-3", TranscriptID: "tr-1a", Seq: 3, StartMs: 12800, EndMs: 19400, OriginalText: "要是能提前一天在微信群里报个餐，或者打个电话订好，中午直接送到单元楼下就太好了。", Highlighted: true},
			{ID: "seg-1-4", TranscriptID: "tr-1a", Seq: 4, StartMs: 19400, EndMs: 25600, OriginalText: "价格的话一顿十二到十五块钱大家都能接受，关键是要少油少盐，米饭蒸得软和一点。"},
			{ID: "seg-1-5", TranscriptID: "tr-1a", Seq: 5, StartMs: 25600, EndMs: 32000, OriginalText: "周末孩子们有时回来，平时周一到周五我基本都是一个人对付一口，有这个服务肯定长期订。"},
		},
	}
	tr1b := &model.TranscriptDetail{
		Summary: model.TranscriptSummary{
			ID:           "tr-1b",
			RecordingID:  "rec-1",
			ModelID:      "paraformer-zh-2024",
			ModelName:    "Paraformer-zh (中文精转 + 标点)",
			Engine:       "sherpa-onnx",
			Status:       model.TranscriptDone,
			SegmentCount: 4,
			ElapsedMs:    2460,
			CreatedAt:    now.Add(-4 * time.Hour),
		},
		Segments: []model.Segment{
			{ID: "seg-1b-1", TranscriptID: "tr-1b", Seq: 1, StartMs: 0, EndMs: 7000, OriginalText: "我们这个小区老年人挺多的，中午自己做饭其实特别不方便，买菜提上五楼太费劲了。"},
			{ID: "seg-1b-2", TranscriptID: "tr-1b", Seq: 2, StartMs: 7000, EndMs: 15000, OriginalText: "社区食堂刚开那会儿我去吃过两回，菜量还行，十一点半以后去基本只剩咸菜和炖豆腐了。"},
			{ID: "seg-1b-3", TranscriptID: "tr-1b", Seq: 3, StartMs: 15000, EndMs: 24000, OriginalText: "要是能提前一天在微信群里报餐，或者打电话订好，中午送到单元楼下就很好。"},
			{ID: "seg-1b-4", TranscriptID: "tr-1b", Seq: 4, StartMs: 24000, EndMs: 32000, OriginalText: "价格一顿十二到十五块钱都能接受，关键少油少盐，米饭蒸软一点，平时周一到周五我肯定长期订。"},
		},
	}
	tr2a := &model.TranscriptDetail{
		Summary: model.TranscriptSummary{
			ID:           "tr-2a",
			RecordingID:  "rec-2",
			ModelID:      "sensevoice-small-int8",
			ModelName:    "SenseVoice-Small (推荐)",
			Engine:       "sherpa-onnx",
			Status:       model.TranscriptDone,
			SegmentCount: 3,
			ElapsedMs:    1540,
			CreatedAt:    now.Add(-2 * time.Hour),
		},
		Segments: []model.Segment{
			{ID: "seg-2-1", TranscriptID: "tr-2a", Seq: 1, StartMs: 0, EndMs: 10500, OriginalText: "目前街道的日间照料中心日均接待约四十位老人，理疗室和阅览室使用率最高。"},
			{ID: "seg-2-2", TranscriptID: "tr-2a", Seq: 2, StartMs: 10500, EndMs: 21500, OriginalText: "最大瓶颈不是场地，而是持证护理人员流动率高，排班经常紧张。", Highlighted: true},
			{ID: "seg-2-3", TranscriptID: "tr-2a", Seq: 3, StartMs: 21500, EndMs: 32000, OriginalText: "下半年计划和周边三所职业院校合作实习岗位，同时引入社区志愿者做助餐配送。"},
		},
	}

	s.transcripts[tr1a.Summary.ID] = tr1a
	s.transcripts[tr1b.Summary.ID] = tr1b
	s.transcripts[tr2a.Summary.ID] = tr2a
	s.recTrans["rec-1"] = []string{"tr-1a", "tr-1b"}
	s.recTrans["rec-2"] = []string{"tr-2a"}

	return s
}

func (s *Service) emit(ev model.Event) {
	s.mu.Lock()
	fns := make([]func(model.Event), 0, len(s.subs))
	for _, fn := range s.subs {
		fns = append(fns, fn)
	}
	s.mu.Unlock()
	for _, fn := range fns {
		fn(ev)
	}
}

func (s *Service) newID(prefix string) string {
	s.nextID++
	return fmt.Sprintf("%s-%d", prefix, s.nextID)
}

func (s *Service) Projects(ctx context.Context) ([]model.Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	counts := make(map[string]int)
	for _, r := range s.recordings {
		counts[r.ProjectID]++
	}
	out := make([]model.Project, len(s.projects))
	for i, p := range s.projects {
		p.RecordingCount = counts[p.ID]
		out[i] = p
	}
	return out, nil
}

func (s *Service) CreateProject(ctx context.Context, name string) (model.Project, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "未命名项目"
	}
	s.mu.Lock()
	p := model.Project{ID: s.newID("proj"), Name: name, CreatedAt: time.Now()}
	s.projects = append(s.projects, p)
	s.mu.Unlock()
	s.emit(model.Event{Kind: model.EventRecordingsChanged})
	return p, nil
}

func (s *Service) RenameProject(ctx context.Context, id, name string) (model.Project, error) {
	name = strings.TrimSpace(name)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.projects {
		if s.projects[i].ID == id {
			if name != "" {
				s.projects[i].Name = name
			}
			return s.projects[i], nil
		}
	}
	return model.Project{}, model.ErrNotFound
}

func (s *Service) DeleteProject(ctx context.Context, id string) error {
	s.mu.Lock()
	if len(s.projects) <= 1 {
		s.mu.Unlock()
		return model.ErrLastProject
	}
	idx := -1
	for i, p := range s.projects {
		if p.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return model.ErrNotFound
	}
	s.projects = append(s.projects[:idx], s.projects[idx+1:]...)
	for recID, rec := range s.recordings {
		if rec.ProjectID == id {
			delete(s.recordings, recID)
		}
	}
	s.mu.Unlock()
	s.emit(model.Event{Kind: model.EventRecordingsChanged})
	return nil
}

func (s *Service) Recordings(ctx context.Context, f model.RecordingFilter) ([]model.RecordingSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := strings.ToLower(strings.TrimSpace(f.Query))
	var out []model.RecordingSummary
	for _, id := range s.recOrder {
		r, ok := s.recordings[id]
		if !ok {
			continue
		}
		if f.ProjectID != "" && r.ProjectID != f.ProjectID {
			continue
		}
		if len(f.Status) > 0 && !slices.Contains(f.Status, r.Status) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(r.Title), q) && !strings.Contains(strings.ToLower(r.Note), q) {
			continue
		}
		out = append(out, s.summaryLocked(r))
	}
	return out, nil
}

func (s *Service) summaryLocked(r *model.Recording) model.RecordingSummary {
	var modelName string
	if tr, ok := s.transcripts[r.ActiveTranscriptID]; ok {
		modelName = tr.Summary.ModelName
	}
	progress := 0
	for _, j := range s.jobs {
		if j.RecordingID == r.ID && (j.State == model.JobRunning || j.State == model.JobQueued) {
			progress = j.Progress
			break
		}
	}
	return model.RecordingSummary{
		ID:                 r.ID,
		ProjectID:          r.ProjectID,
		Title:              r.Title,
		DurationMs:         r.DurationMs,
		Status:             r.Status,
		ActiveTranscriptID: r.ActiveTranscriptID,
		ActiveModelName:    modelName,
		TranscriptCount:    len(s.recTrans[r.ID]),
		Progress:           progress,
		LastError:          r.LastError,
		CreatedAt:          r.CreatedAt,
		UpdatedAt:          r.UpdatedAt,
	}
}

func (s *Service) Recording(ctx context.Context, id string) (model.RecordingDetail, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.recordings[id]
	if !ok {
		return model.RecordingDetail{}, model.ErrNotFound
	}
	recCopy := *r
	recCopy.Waveform = slices.Clone(r.Waveform)
	var summaries []model.TranscriptSummary
	for _, tid := range s.recTrans[id] {
		if td, ok := s.transcripts[tid]; ok {
			summaries = append(summaries, td.Summary)
		}
	}
	var active *model.TranscriptDetail
	if td, ok := s.transcripts[r.ActiveTranscriptID]; ok {
		cp := *td
		cp.Segments = slices.Clone(td.Segments)
		active = &cp
	}
	return model.RecordingDetail{
		Recording:        recCopy,
		Transcripts:      summaries,
		ActiveTranscript: active,
	}, nil
}

func (s *Service) ImportFiles(ctx context.Context, projectID string, paths []string) ([]model.RecordingSummary, error) {
	s.mu.Lock()
	if projectID == "" && len(s.projects) > 0 {
		projectID = s.projects[0].ID
	}
	var created []model.RecordingSummary
	now := time.Now()
	for _, p := range paths {
		base := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
		if base == "" {
			base = "新导入录音"
		}
		r := &model.Recording{
			ID:         s.newID("rec"),
			ProjectID:  projectID,
			Title:      base,
			SourcePath: p,
			AudioPath:  s.sampleWAV,
			DurationMs: 32000,
			SampleRate: 16000,
			Waveform:   makeSampleWaveform(200, float64(len(s.recOrder)+1)),
			Status:     model.StatusImported,
			CreatedAt:  now,
			UpdatedAt:  now,
		}
		s.recordings[r.ID] = r
		s.recOrder = append([]string{r.ID}, s.recOrder...)
		created = append(created, s.summaryLocked(r))
	}
	s.mu.Unlock()
	s.emit(model.Event{Kind: model.EventRecordingsChanged})
	return created, nil
}

func (s *Service) UpdateRecording(ctx context.Context, id string, p model.RecordingPatch) (model.Recording, error) {
	s.mu.Lock()
	r, ok := s.recordings[id]
	if !ok {
		s.mu.Unlock()
		return model.Recording{}, model.ErrNotFound
	}
	oldTitle, oldNote, oldStatus := r.Title, r.Note, r.Status
	if p.Title != nil {
		r.Title = strings.TrimSpace(*p.Title)
	}
	if p.ProjectID != nil {
		r.ProjectID = *p.ProjectID
	}
	if p.Note != nil {
		r.Note = *p.Note
	}
	if p.Status != nil {
		r.Status = *p.Status
	}
	r.UpdatedAt = time.Now()
	newTitle, newNote, newStatus := r.Title, r.Note, r.Status
	s.undoStacks[id] = append(s.undoStacks[id], undoEntry{
		label: "修改录音信息",
		before: func() {
			r.Title, r.Note, r.Status = oldTitle, oldNote, oldStatus
		},
		after: func() {
			r.Title, r.Note, r.Status = newTitle, newNote, newStatus
		},
	})
	s.redoStacks[id] = nil
	out := *r
	s.mu.Unlock()
	s.emit(model.Event{Kind: model.EventRecordingsChanged, RecordingID: id})
	return out, nil
}

func (s *Service) DeleteRecording(ctx context.Context, id string) error {
	s.mu.Lock()
	if _, ok := s.recordings[id]; !ok {
		s.mu.Unlock()
		return model.ErrNotFound
	}
	delete(s.recordings, id)
	for _, tid := range s.recTrans[id] {
		delete(s.transcripts, tid)
	}
	delete(s.recTrans, id)
	s.mu.Unlock()
	s.emit(model.Event{Kind: model.EventRecordingsChanged, RecordingID: id})
	return nil
}

func (s *Service) Transcript(ctx context.Context, transcriptID string) (model.TranscriptDetail, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	td, ok := s.transcripts[transcriptID]
	if !ok {
		return model.TranscriptDetail{}, model.ErrNotFound
	}
	cp := *td
	cp.Segments = slices.Clone(td.Segments)
	return cp, nil
}

func (s *Service) SetActiveTranscript(ctx context.Context, recordingID, transcriptID string) error {
	s.mu.Lock()
	r, ok := s.recordings[recordingID]
	if !ok {
		s.mu.Unlock()
		return model.ErrNotFound
	}
	if _, ok := s.transcripts[transcriptID]; !ok {
		s.mu.Unlock()
		return model.ErrNotFound
	}
	r.ActiveTranscriptID = transcriptID
	r.UpdatedAt = time.Now()
	s.mu.Unlock()
	s.emit(model.Event{Kind: model.EventTranscriptUpdated, RecordingID: recordingID, TranscriptID: transcriptID})
	return nil
}

func (s *Service) DeleteTranscript(ctx context.Context, transcriptID string) error {
	s.mu.Lock()
	td, ok := s.transcripts[transcriptID]
	if !ok {
		s.mu.Unlock()
		return model.ErrNotFound
	}
	recID := td.Summary.RecordingID
	delete(s.transcripts, transcriptID)
	ids := s.recTrans[recID]
	var next []string
	for _, id := range ids {
		if id != transcriptID {
			next = append(next, id)
		}
	}
	s.recTrans[recID] = next
	if r, ok := s.recordings[recID]; ok && r.ActiveTranscriptID == transcriptID {
		if len(next) > 0 {
			r.ActiveTranscriptID = next[0]
		} else {
			r.ActiveTranscriptID = ""
			r.Status = model.StatusImported
		}
	}
	s.mu.Unlock()
	s.emit(model.Event{Kind: model.EventRecordingsChanged, RecordingID: recID})
	return nil
}

func (s *Service) UpdateSegment(ctx context.Context, segmentID string, p model.SegmentPatch) (model.Segment, error) {
	s.mu.Lock()
	var targetTD *model.TranscriptDetail
	idx := -1
	for _, td := range s.transcripts {
		for i := range td.Segments {
			if td.Segments[i].ID == segmentID {
				targetTD = td
				idx = i
				break
			}
		}
		if targetTD != nil {
			break
		}
	}
	if targetTD == nil {
		s.mu.Unlock()
		return model.Segment{}, model.ErrNotFound
	}
	before := targetTD.Segments[idx]
	seg := before
	if p.RevertText {
		seg.EditedText = ""
	} else if p.EditedText != nil {
		if *p.EditedText == seg.OriginalText {
			seg.EditedText = ""
		} else {
			seg.EditedText = *p.EditedText
		}
	}
	if p.Highlighted != nil {
		seg.Highlighted = *p.Highlighted
	}
	if p.Note != nil {
		seg.Note = *p.Note
	}
	targetTD.Segments[idx] = seg
	recountEdited(targetTD)
	recID := targetTD.Summary.RecordingID
	after := seg
	s.undoStacks[recID] = append(s.undoStacks[recID], undoEntry{
		label: "修改句段内容",
		before: func() {
			targetTD.Segments[idx] = before
			recountEdited(targetTD)
		},
		after: func() {
			targetTD.Segments[idx] = after
			recountEdited(targetTD)
		},
	})
	s.redoStacks[recID] = nil
	s.mu.Unlock()
	s.emit(model.Event{Kind: model.EventTranscriptUpdated, RecordingID: recID, TranscriptID: targetTD.Summary.ID})
	return seg, nil
}

func recountEdited(td *model.TranscriptDetail) {
	n := 0
	for _, seg := range td.Segments {
		if seg.IsEdited() {
			n++
		}
	}
	td.Summary.EditedCount = n
}

func (s *Service) Undo(ctx context.Context, recordingID string) (string, error) {
	s.mu.Lock()
	stack := s.undoStacks[recordingID]
	if len(stack) == 0 {
		s.mu.Unlock()
		return "", nil
	}
	e := stack[len(stack)-1]
	s.undoStacks[recordingID] = stack[:len(stack)-1]
	e.before()
	s.redoStacks[recordingID] = append(s.redoStacks[recordingID], e)
	s.mu.Unlock()
	s.emit(model.Event{Kind: model.EventTranscriptUpdated, RecordingID: recordingID})
	return e.label, nil
}

func (s *Service) Redo(ctx context.Context, recordingID string) (string, error) {
	s.mu.Lock()
	stack := s.redoStacks[recordingID]
	if len(stack) == 0 {
		s.mu.Unlock()
		return "", nil
	}
	e := stack[len(stack)-1]
	s.redoStacks[recordingID] = stack[:len(stack)-1]
	e.after()
	s.undoStacks[recordingID] = append(s.undoStacks[recordingID], e)
	s.mu.Unlock()
	s.emit(model.Event{Kind: model.EventTranscriptUpdated, RecordingID: recordingID})
	return e.label, nil
}

func (s *Service) Search(ctx context.Context, projectID, query string) ([]model.SearchHit, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var hits []model.SearchHit
	for _, id := range s.recOrder {
		r, ok := s.recordings[id]
		if !ok || (projectID != "" && r.ProjectID != projectID) {
			continue
		}
		td, ok := s.transcripts[r.ActiveTranscriptID]
		if !ok {
			continue
		}
		for _, seg := range td.Segments {
			txt := seg.EffectiveText()
			if strings.Contains(strings.ToLower(txt), q) || strings.Contains(strings.ToLower(seg.Note), q) {
				hits = append(hits, model.SearchHit{
					RecordingID:    r.ID,
					RecordingTitle: r.Title,
					ProjectID:      r.ProjectID,
					TranscriptID:   td.Summary.ID,
					SegmentID:      seg.ID,
					StartMs:        seg.StartMs,
					EndMs:          seg.EndMs,
					Text:           txt,
				})
			}
		}
	}
	return hits, nil
}

func (s *Service) Environment(ctx context.Context) (model.EnvStatus, error) {
	return model.EnvStatus{
		Arch:            runtime.GOARCH,
		FFmpegAvailable: true,
		FFmpegPath:      "/opt/homebrew/bin/ffmpeg",
		UVAvailable:     true,
		PythonPath:      "/opt/homebrew/bin/python3",
		SherpaAvailable: true,
		SherpaVersion:   "1.12.0-fake",
		ModelsDir:       filepath.Join(s.tempDir, "models"),
		WorkersDir:      "workers",
	}, nil
}

func (s *Service) Models(ctx context.Context) ([]model.ModelInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.models), nil
}

func (s *Service) DownloadModel(ctx context.Context, modelID, mirrorPrefix string) (model.Job, error) {
	s.mu.Lock()
	idx := -1
	for i, m := range s.models {
		if m.Spec.ID == modelID {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return model.Job{}, model.ErrNotFound
	}
	now := time.Now()
	s.models[idx].Installed = true
	s.models[idx].DiskBytes = int64(s.models[idx].Spec.SizeMB) * 1024 * 1024
	job := model.Job{
		ID:         s.newID("job"),
		Kind:       model.JobDownload,
		State:      model.JobDone,
		Title:      "下载模型 " + s.models[idx].Spec.Name,
		Stage:      "已完成",
		Progress:   100,
		ModelID:    modelID,
		StartedAt:  now,
		FinishedAt: &now,
	}
	s.jobs = append([]model.Job{job}, s.jobs...)
	s.mu.Unlock()
	s.emit(model.Event{Kind: model.EventModelsChanged, ModelID: modelID})
	return job, nil
}

func (s *Service) DeleteModel(ctx context.Context, modelID string) error {
	s.mu.Lock()
	for i := range s.models {
		if s.models[i].Spec.ID == modelID {
			s.models[i].Installed = false
			s.models[i].DiskBytes = 0
			s.mu.Unlock()
			s.emit(model.Event{Kind: model.EventModelsChanged, ModelID: modelID})
			return nil
		}
	}
	s.mu.Unlock()
	return model.ErrNotFound
}

func (s *Service) StartTranscribe(ctx context.Context, recordingID, modelID string) (model.Job, error) {
	s.mu.Lock()
	r, ok := s.recordings[recordingID]
	if !ok {
		s.mu.Unlock()
		return model.Job{}, model.ErrNotFound
	}
	var mInfo *model.ModelInfo
	for i := range s.models {
		if s.models[i].Spec.ID == modelID {
			mInfo = &s.models[i]
			break
		}
	}
	if mInfo == nil {
		s.mu.Unlock()
		return model.Job{}, model.ErrNotFound
	}
	if !mInfo.Installed {
		s.mu.Unlock()
		return model.Job{}, model.ErrModelNotReady
	}
	now := time.Now()
	tid := s.newID("tr")
	td := &model.TranscriptDetail{
		Summary: model.TranscriptSummary{
			ID:           tid,
			RecordingID:  recordingID,
			ModelID:      modelID,
			ModelName:    mInfo.Spec.Name,
			Engine:       mInfo.Spec.Engine,
			Status:       model.TranscriptDone,
			SegmentCount: 3,
			ElapsedMs:    920,
			CreatedAt:    now,
		},
		Segments: []model.Segment{
			{ID: s.newID("seg"), TranscriptID: tid, Seq: 1, StartMs: 0, EndMs: 10000, OriginalText: "这是使用 " + mInfo.Spec.Name + " 生成的模拟转写第一段，用于界面预览与交互测试。"},
			{ID: s.newID("seg"), TranscriptID: tid, Seq: 2, StartMs: 10000, EndMs: 21000, OriginalText: "点击左侧时间戳可以直接跳转到对应音频位置，点击正文可以就地修改错别字。"},
			{ID: s.newID("seg"), TranscriptID: tid, Seq: 3, StartMs: 21000, EndMs: 32000, OriginalText: "修改完成后可以直接复制或导出为 Markdown、TXT、SRT，方便后续整理调研报告。"},
		},
	}
	s.transcripts[tid] = td
	s.recTrans[recordingID] = append([]string{tid}, s.recTrans[recordingID]...)
	r.ActiveTranscriptID = tid
	r.Status = model.StatusReady
	r.UpdatedAt = now
	job := model.Job{
		ID:           s.newID("job"),
		Kind:         model.JobTranscribe,
		State:        model.JobDone,
		Title:        "转写 " + r.Title,
		Stage:        "转写完成",
		Progress:     100,
		RecordingID:  recordingID,
		TranscriptID: tid,
		ModelID:      modelID,
		StartedAt:    now,
		FinishedAt:   &now,
	}
	s.jobs = append([]model.Job{job}, s.jobs...)
	s.mu.Unlock()
	s.emit(model.Event{Kind: model.EventRecordingsChanged, RecordingID: recordingID, TranscriptID: tid})
	return job, nil
}

func (s *Service) Jobs(ctx context.Context) ([]model.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.jobs), nil
}

func (s *Service) CancelJob(ctx context.Context, jobID string) error {
	return nil
}

func (s *Service) FormatTranscript(ctx context.Context, transcriptID string, opts model.ExportOptions) (string, error) {
	s.mu.Lock()
	td, ok := s.transcripts[transcriptID]
	if !ok {
		s.mu.Unlock()
		return "", model.ErrNotFound
	}
	rec := s.recordings[td.Summary.RecordingID]
	title := ""
	if rec != nil {
		title = rec.Title
	}
	segs := slices.Clone(td.Segments)
	summary := td.Summary
	s.mu.Unlock()

	var filtered []model.Segment
	for _, seg := range segs {
		if opts.HighlightedOnly && !seg.Highlighted {
			continue
		}
		filtered = append(filtered, seg)
	}

	switch opts.Format {
	case model.ExportJSON:
		b, err := json.MarshalIndent(struct {
			Title      string                  `json:"title"`
			Transcript model.TranscriptSummary `json:"transcript"`
			Segments   []model.Segment         `json:"segments"`
		}{Title: title, Transcript: summary, Segments: filtered}, "", "  ")
		return string(b), err
	case model.ExportSRT:
		var b strings.Builder
		for i, seg := range filtered {
			fmt.Fprintf(&b, "%d\n%s --> %s\n%s\n\n", i+1, formatSRTTime(seg.StartMs), formatSRTTime(seg.EndMs), seg.EffectiveText())
		}
		return b.String(), nil
	case model.ExportTXT:
		var b strings.Builder
		for _, seg := range filtered {
			if opts.IncludeTimestamps {
				fmt.Fprintf(&b, "[%s] %s\n", formatMMSS(seg.StartMs), seg.EffectiveText())
			} else {
				fmt.Fprintf(&b, "%s\n", seg.EffectiveText())
			}
		}
		return b.String(), nil
	case model.ExportMarkdownPlain:
		var b strings.Builder
		fmt.Fprintf(&b, "# %s\n\n", title)
		for _, seg := range filtered {
			fmt.Fprintf(&b, "%s\n\n", seg.EffectiveText())
			if opts.IncludeNotes && seg.Note != "" {
				fmt.Fprintf(&b, "> 批注：%s\n\n", seg.Note)
			}
		}
		return b.String(), nil
	default: // ExportMarkdown
		var b strings.Builder
		fmt.Fprintf(&b, "# %s\n\n", title)
		fmt.Fprintf(&b, "- 模型：%s\n\n", summary.ModelName)
		for _, seg := range filtered {
			prefix := ""
			if seg.Highlighted {
				prefix = "★ "
			}
			fmt.Fprintf(&b, "**[%s]** %s%s\n\n", formatMMSS(seg.StartMs), prefix, seg.EffectiveText())
			if opts.IncludeNotes && seg.Note != "" {
				fmt.Fprintf(&b, "> 批注：%s\n\n", seg.Note)
			}
		}
		return b.String(), nil
	}
}

func (s *Service) ExportTranscript(ctx context.Context, transcriptID string, opts model.ExportOptions, path string) error {
	content, err := s.FormatTranscript(ctx, transcriptID, opts)
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

func (s *Service) ExportProject(ctx context.Context, projectID string, opts model.ExportOptions, dirPath string) (int, error) {
	if err := os.MkdirAll(dirPath, 0o755); err != nil {
		return 0, err
	}
	recs, err := s.Recordings(ctx, model.RecordingFilter{ProjectID: projectID})
	if err != nil {
		return 0, err
	}
	ext := ".md"
	switch opts.Format {
	case model.ExportTXT:
		ext = ".txt"
	case model.ExportSRT:
		ext = ".srt"
	case model.ExportJSON:
		ext = ".json"
	}
	n := 0
	for _, r := range recs {
		if r.ActiveTranscriptID == "" {
			continue
		}
		out := filepath.Join(dirPath, r.Title+ext)
		if err := s.ExportTranscript(ctx, r.ActiveTranscriptID, opts, out); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func (s *Service) Subscribe(fn func(model.Event)) func() {
	s.mu.Lock()
	s.nextSubID++
	id := s.nextSubID
	s.subs[id] = fn
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.subs, id)
		s.mu.Unlock()
	}
}

func (s *Service) Close() error {
	if s.tempDir != "" {
		_ = os.RemoveAll(s.tempDir)
	}
	return nil
}

func formatMMSS(ms int64) string {
	sec := ms / 1000
	return fmt.Sprintf("%02d:%02d", sec/60, sec%60)
}

func formatSRTTime(ms int64) string {
	h := ms / 3600000
	m := (ms % 3600000) / 60000
	sec := (ms % 60000) / 1000
	rem := ms % 1000
	return fmt.Sprintf("%02d:%02d:%02d,%03d", h, m, sec, rem)
}

func makeSampleWaveform(bins int, seed float64) []float32 {
	out := make([]float32, bins)
	for i := 0; i < bins; i++ {
		t := float64(i) / float64(bins)
		v := 0.25 + 0.55*math.Abs(math.Sin(t*19.0+seed)*math.Cos(t*7.0+seed*0.5))
		if i%17 == 0 || i%17 == 1 {
			v *= 0.2
		}
		if v > 1 {
			v = 1
		}
		out[i] = float32(v)
	}
	return out
}

// writeToneWAV writes a gentle speech-like modulated WAV file so mygo/audio
// can actually play and seek in TING_FAKE=1 mode.
func writeToneWAV(path string, sampleRate, seconds int) error {
	totalSamples := sampleRate * seconds
	dataSize := totalSamples * 2
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	var hdr [44]byte
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(36+dataSize))
	copy(hdr[8:12], "WAVE")
	copy(hdr[12:16], "fmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(hdr[22:24], 1) // mono
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(hdr[28:32], uint32(sampleRate*2))
	binary.LittleEndian.PutUint16(hdr[32:34], 2)
	binary.LittleEndian.PutUint16(hdr[34:36], 16)
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], uint32(dataSize))
	if _, err := f.Write(hdr[:]); err != nil {
		return err
	}

	buf := make([]byte, 4096)
	pos := 0
	for i := 0; i < totalSamples; i++ {
		t := float64(i) / float64(sampleRate)
		env := 0.5 + 0.5*math.Sin(2*math.Pi*1.5*t)
		sample := int16(env * 4000 * math.Sin(2*math.Pi*220*t))
		binary.LittleEndian.PutUint16(buf[pos:pos+2], uint16(sample))
		pos += 2
		if pos == len(buf) {
			if _, err := f.Write(buf); err != nil {
				return err
			}
			pos = 0
		}
	}
	if pos > 0 {
		if _, err := f.Write(buf[:pos]); err != nil {
			return err
		}
	}
	return nil
}
