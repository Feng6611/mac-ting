// Package ui implements Ting's native MyGo interface for local Chinese
// audio transcription and proofreading. It communicates with the backend
// exclusively through model.Service.
package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"ting/internal/model"
)

const (
	titleBarH = 52
	sidebarW  = 276
)

// Hooks provides host window operations to App. In headless tests the defaults
// run synchronously on the calling goroutine.
type Hooks struct {
	Post       func(fn func())
	Invalidate func()
	OpenFiles  func() ([]string, error)
	OpenFolder func() ([]string, error)
	SavePath   func(defaultName, ext string) (string, error)
	PickDir    func() (string, error)
}

type serialWorker struct {
	mu      sync.Mutex
	q       []func()
	running bool
}

func (w *serialWorker) submit(fn func()) {
	w.mu.Lock()
	w.q = append(w.q, fn)
	if !w.running {
		w.running = true
		go w.run()
	}
	w.mu.Unlock()
}

func (w *serialWorker) run() {
	for {
		w.mu.Lock()
		if len(w.q) == 0 {
			w.running = false
			w.mu.Unlock()
			return
		}
		fn := w.q[0]
		w.q = w.q[1:]
		w.mu.Unlock()
		fn()
	}
}

type segFilter int

const (
	segFilterAll segFilter = iota
	segFilterHighlighted
	segFilterEdited
)

type modelsModalState struct {
	open         bool
	mirrorPrefix string
}

type exportModalState struct {
	open      bool
	formatIdx int
	hlOnly    bool
	notes     bool
	preview   string
	loading   bool
}

type textModalState struct {
	open     bool
	targetID string
	value    string
}

var exportFormats = []model.ExportFormat{
	model.ExportMarkdown,
	model.ExportMarkdownPlain,
	model.ExportTXT,
	model.ExportSRT,
	model.ExportJSON,
}

var playbackSpeeds = []float64{0.75, 1.0, 1.25, 1.5, 2.0}

// App holds all UI state for the Ting main window.
type App struct {
	svc model.Service
	ctx context.Context

	async      bool
	spawn      func(func())
	bg         func(func())
	post       func(func())
	invalidate func()
	openFiles  func() ([]string, error)
	openFolder func() ([]string, error)
	savePath   func(defaultName, ext string) (string, error)
	pickDir    func() (string, error)
	services   ui.Services
	work       serialWorker
	unsub      func()

	// Data state
	projects        []model.Project
	selectedProject string // "" = all projects
	recordings      []model.RecordingSummary
	selectedRecID   string
	detail          *model.RecordingDetail
	models          []model.ModelInfo
	selectedModelID string
	env             model.EnvStatus
	jobs            []model.Job

	// Audio playback & waveform
	player     *audioPlayer
	waveH      ui.Handle
	followPlay bool

	// Inline proofreading state
	segFilter    segFilter
	editingSegID string
	editDraft    string
	editNote     string
	editJustOpen bool
	noteDraft    string
	noteRecID    string

	// Search state
	searchQuery   string
	lastSearched  string
	searchAt      time.Time
	searchH       ui.Handle
	searchHits    []model.SearchHit
	searchOpen    bool
	pendingSeekMs int64
	hasPendingSk  bool

	// Modals
	modelsM  modelsModalState
	exportM  exportModalState
	newProjM textModalState
	renameM  textModalState

	// Window bookkeeping
	menu   menuState
	defers []func()
	msgs   []string
	clock  time.Time
}

// New creates an App bound to svc. Call Start() after attaching hooks (or directly in tests).
func New(svc model.Service) *App {
	a := &App{
		svc:        svc,
		ctx:        context.Background(),
		spawn:      func(f func()) { f() },
		bg:         func(f func()) { f() },
		post:       func(f func()) { f() },
		invalidate: func() {},
		openFiles:  func() ([]string, error) { return nil, nil },
		openFolder: func() ([]string, error) { return nil, nil },
		savePath:   func(string, string) (string, error) { return "", nil },
		pickDir:    func() (string, error) { return "", nil },
		followPlay: true,
	}
	a.player = newAudioPlayer(func() {
		a.post(func() { a.invalidate() })
	})
	return a
}

// Attach connects App to a live MyGo window and switches service calls to background goroutines.
func (a *App) Attach(h Hooks) {
	a.async = true
	if h.Post != nil {
		a.post = h.Post
	}
	if h.Invalidate != nil {
		a.invalidate = h.Invalidate
	}
	if h.OpenFiles != nil {
		a.openFiles = h.OpenFiles
	}
	if h.OpenFolder != nil {
		a.openFolder = h.OpenFolder
	}
	if h.SavePath != nil {
		a.savePath = h.SavePath
	}
	if h.PickDir != nil {
		a.pickDir = h.PickDir
	}
	a.spawn = a.work.submit
	a.bg = func(f func()) { go f() }
}

// Start loads initial data and subscribes to live backend events.
func (a *App) Start() {
	if a.unsub == nil {
		a.unsub = a.svc.Subscribe(func(ev model.Event) {
			a.post(func() { a.handleEvent(ev) })
		})
	}
	a.reloadAll()
}

// Close releases subscriptions and audio stream handles.
func (a *App) Close() {
	if a.unsub != nil {
		a.unsub()
		a.unsub = nil
	}
	a.player.Close()
}

func (a *App) toast(msg string) {
	if msg != "" {
		a.msgs = append(a.msgs, msg)
	}
}

func (a *App) later(fn func()) {
	a.defers = append(a.defers, fn)
}

func (a *App) runDeferred() {
	for len(a.defers) > 0 {
		q := a.defers
		a.defers = nil
		for _, fn := range q {
			fn()
		}
	}
}

func (a *App) handleEvent(ev model.Event) {
	switch ev.Kind {
	case model.EventModelsChanged:
		a.reloadModelsAndEnv()
	case model.EventJobUpdated:
		a.reloadJobs()
		a.reloadRecordings(false)
		if ev.RecordingID != "" && ev.RecordingID == a.selectedRecID {
			a.reloadDetail(a.selectedRecID)
		}
		if ev.ModelID != "" {
			a.reloadModelsAndEnv()
		}
	case model.EventTranscriptUpdated:
		if ev.RecordingID == "" || ev.RecordingID == a.selectedRecID {
			a.reloadDetail(a.selectedRecID)
		}
		a.reloadRecordings(false)
	default:
		a.reloadProjects()
		a.reloadRecordings(false)
		if a.selectedRecID != "" && (ev.RecordingID == "" || ev.RecordingID == a.selectedRecID) {
			a.reloadDetail(a.selectedRecID)
		}
	}
}

func (a *App) reloadAll() {
	a.reloadProjects()
	a.reloadModelsAndEnv()
	a.reloadJobs()
	a.reloadRecordings(true)
}

func (a *App) reloadProjects() {
	a.spawn(func() {
		projs, err := a.svc.Projects(a.ctx)
		a.post(func() {
			if err != nil {
				return
			}
			a.projects = projs
			a.invalidate()
		})
	})
}

func (a *App) reloadModelsAndEnv() {
	a.spawn(func() {
		models, errM := a.svc.Models(a.ctx)
		env, errE := a.svc.Environment(a.ctx)
		a.post(func() {
			if errM == nil {
				a.models = models
				a.ensureSelectedModel()
			}
			if errE == nil {
				a.env = env
			}
			a.invalidate()
		})
	})
}

func (a *App) ensureSelectedModel() {
	if a.selectedModelID != "" {
		for _, m := range a.models {
			if m.Spec.ID == a.selectedModelID {
				return
			}
		}
	}
	// Prefer an installed recommended model, else any installed model, else first recommended.
	for _, m := range a.models {
		if m.Installed && m.Spec.Recommended {
			a.selectedModelID = m.Spec.ID
			return
		}
	}
	for _, m := range a.models {
		if m.Installed {
			a.selectedModelID = m.Spec.ID
			return
		}
	}
	for _, m := range a.models {
		if m.Spec.Recommended {
			a.selectedModelID = m.Spec.ID
			return
		}
	}
	if len(a.models) > 0 {
		a.selectedModelID = a.models[0].Spec.ID
	}
}

func (a *App) reloadJobs() {
	a.spawn(func() {
		jobs, err := a.svc.Jobs(a.ctx)
		a.post(func() {
			if err != nil {
				return
			}
			a.jobs = jobs
			a.invalidate()
		})
	})
}

func (a *App) reloadRecordings(autoSelect bool) {
	projID := a.selectedProject
	a.spawn(func() {
		recs, err := a.svc.Recordings(a.ctx, model.RecordingFilter{ProjectID: projID})
		a.post(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			a.recordings = recs
			stillExists := false
			for _, r := range recs {
				if r.ID == a.selectedRecID {
					stillExists = true
					break
				}
			}
			if !stillExists && (autoSelect || a.selectedRecID != "") {
				if len(recs) > 0 {
					a.selectRecording(recs[0].ID)
				} else {
					a.selectedRecID = ""
					a.detail = nil
					a.player.Load("", 0)
				}
			} else if autoSelect && a.selectedRecID == "" && len(recs) > 0 {
				a.selectRecording(recs[0].ID)
			}
			a.invalidate()
		})
	})
}

func (a *App) selectRecording(id string) {
	if id == "" {
		a.selectedRecID = ""
		a.detail = nil
		a.player.Load("", 0)
		return
	}
	if a.selectedRecID != id {
		a.editingSegID = ""
		a.segFilter = segFilterAll
		a.player.Pause()
		a.player.SetLoop(false, 0, 0)
		a.player.SeekMs(0, false)
	}
	a.selectedRecID = id
	a.reloadDetail(id)
}

func (a *App) reloadDetail(id string) {
	if id == "" {
		return
	}
	a.spawn(func() {
		det, err := a.svc.Recording(a.ctx, id)
		a.post(func() {
			if err != nil || a.selectedRecID != id {
				return
			}
			a.detail = &det
			if a.noteRecID != det.Recording.ID {
				a.noteRecID = det.Recording.ID
				a.noteDraft = det.Recording.Note
			}
			a.player.Load(det.Recording.AudioPath, det.Recording.DurationMs)
			if a.hasPendingSk {
				ms := a.pendingSeekMs
				a.hasPendingSk = false
				a.player.SeekMs(ms, true)
			}
			if a.exportM.open {
				a.refreshExportPreview()
			}
			a.invalidate()
		})
	})
}

// ---- Actions ----

func (a *App) targetImportProjectID() string {
	if a.selectedProject != "" {
		return a.selectedProject
	}
	if len(a.projects) > 0 {
		return a.projects[0].ID
	}
	return ""
}

func (a *App) triggerImportFiles() {
	a.bg(func() {
		paths, err := a.openFiles()
		if err != nil {
			a.post(func() { a.toast(err.Error()) })
			return
		}
		if len(paths) == 0 {
			return
		}
		a.post(func() { a.importPaths(paths) })
	})
}

func (a *App) triggerImportFolder() {
	a.bg(func() {
		paths, err := a.openFolder()
		if err != nil {
			a.post(func() { a.toast(err.Error()) })
			return
		}
		if len(paths) == 0 {
			return
		}
		a.post(func() { a.importPaths(paths) })
	})
}

func (a *App) importPaths(paths []string) {
	if len(paths) == 0 {
		return
	}
	projID := a.targetImportProjectID()
	a.spawn(func() {
		created, err := a.svc.ImportFiles(a.ctx, projID, paths)
		a.post(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			if len(created) > 0 {
				a.toast(fmt.Sprintf("已导入 %d 条录音", len(created)))
				a.selectedRecID = created[0].ID
			}
			a.reloadProjects()
			a.reloadRecordings(false)
			if len(created) > 0 {
				a.reloadDetail(created[0].ID)
			}
		})
	})
}

func (a *App) startTranscribe(recID, modelID string) {
	if recID == "" {
		return
	}
	if modelID == "" {
		modelID = a.selectedModelID
	}
	if modelID == "" {
		a.modelsM.open = true
		return
	}
	if !a.isModelInstalled(modelID) {
		a.toast(sNeedModelFirst)
		a.modelsM.open = true
		return
	}
	a.spawn(func() {
		_, err := a.svc.StartTranscribe(a.ctx, recID, modelID)
		a.post(func() {
			if err != nil {
				if err == model.ErrModelNotReady {
					a.toast(sNeedModelFirst)
					a.modelsM.open = true
					return
				}
				a.toast(err.Error())
				return
			}
			a.toast("已开始本地离线转写")
			a.reloadJobs()
			a.reloadRecordings(false)
			if recID == a.selectedRecID {
				a.reloadDetail(recID)
			}
		})
	})
}

func (a *App) switchTranscript(recID, transcriptID string) {
	if recID == "" || transcriptID == "" {
		return
	}
	a.editingSegID = ""
	a.spawn(func() {
		err := a.svc.SetActiveTranscript(a.ctx, recID, transcriptID)
		a.post(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			a.reloadDetail(recID)
			a.reloadRecordings(false)
		})
	})
}

func (a *App) deleteTranscript(transcriptID string) {
	if transcriptID == "" {
		return
	}
	recID := a.selectedRecID
	a.spawn(func() {
		err := a.svc.DeleteTranscript(a.ctx, transcriptID)
		a.post(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			a.toast("已删除该转写版本")
			a.reloadDetail(recID)
			a.reloadRecordings(false)
		})
	})
}

func (a *App) beginEditSegment(seg model.Segment) {
	a.editingSegID = seg.ID
	a.editDraft = seg.EffectiveText()
	a.editNote = seg.Note
	a.editJustOpen = true
}

func (a *App) commitEditSegment() {
	if a.editingSegID == "" {
		return
	}
	segID := a.editingSegID
	text := strings.TrimSpace(a.editDraft)
	note := strings.TrimSpace(a.editNote)
	a.editingSegID = ""
	a.spawn(func() {
		_, err := a.svc.UpdateSegment(a.ctx, segID, model.SegmentPatch{
			EditedText: &text,
			Note:       &note,
		})
		a.post(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			a.reloadDetail(a.selectedRecID)
		})
	})
}

func (a *App) cancelEditSegment() {
	a.editingSegID = ""
}

func (a *App) revertSegment(segID string) {
	a.spawn(func() {
		_, err := a.svc.UpdateSegment(a.ctx, segID, model.SegmentPatch{RevertText: true})
		a.post(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			a.toast("已恢复模型原稿")
			a.reloadDetail(a.selectedRecID)
		})
	})
}

func (a *App) toggleHighlight(seg model.Segment) {
	next := !seg.Highlighted
	a.spawn(func() {
		_, err := a.svc.UpdateSegment(a.ctx, seg.ID, model.SegmentPatch{Highlighted: &next})
		a.post(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			a.reloadDetail(a.selectedRecID)
		})
	})
}

func (a *App) toggleReviewed(rec model.Recording) {
	next := model.StatusReviewed
	if rec.Status == model.StatusReviewed {
		next = model.StatusReady
	}
	a.spawn(func() {
		_, err := a.svc.UpdateRecording(a.ctx, rec.ID, model.RecordingPatch{Status: &next})
		a.post(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			a.reloadDetail(rec.ID)
			a.reloadRecordings(false)
		})
	})
}

func (a *App) saveRecordingNote() {
	if a.detail == nil {
		return
	}
	recID := a.detail.Recording.ID
	note := strings.TrimSpace(a.noteDraft)
	if note == a.detail.Recording.Note {
		return
	}
	a.spawn(func() {
		_, err := a.svc.UpdateRecording(a.ctx, recID, model.RecordingPatch{Note: &note})
		a.post(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			a.reloadDetail(recID)
		})
	})
}

func (a *App) renameRecording(id, newTitle string) {
	newTitle = strings.TrimSpace(newTitle)
	if id == "" || newTitle == "" {
		return
	}
	a.spawn(func() {
		_, err := a.svc.UpdateRecording(a.ctx, id, model.RecordingPatch{Title: &newTitle})
		a.post(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			a.reloadRecordings(false)
			if id == a.selectedRecID {
				a.reloadDetail(id)
			}
		})
	})
}

func (a *App) deleteRecording(id string) {
	if id == "" {
		return
	}
	a.spawn(func() {
		err := a.svc.DeleteRecording(a.ctx, id)
		a.post(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			if a.selectedRecID == id {
				a.selectedRecID = ""
				a.detail = nil
				a.player.Load("", 0)
			}
			a.toast("已删除录音")
			a.reloadProjects()
			a.reloadRecordings(true)
		})
	})
}

func (a *App) createProject(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	a.spawn(func() {
		p, err := a.svc.CreateProject(a.ctx, name)
		a.post(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			a.selectedProject = p.ID
			a.toast("已新建项目：" + p.Name)
			a.reloadProjects()
			a.reloadRecordings(true)
		})
	})
}

func (a *App) undo() {
	if a.selectedRecID == "" {
		return
	}
	recID := a.selectedRecID
	a.spawn(func() {
		label, err := a.svc.Undo(a.ctx, recID)
		a.post(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			if label != "" {
				a.toast("已撤销：" + label)
				a.reloadDetail(recID)
				a.reloadRecordings(false)
			}
		})
	})
}

func (a *App) redo() {
	if a.selectedRecID == "" {
		return
	}
	recID := a.selectedRecID
	a.spawn(func() {
		label, err := a.svc.Redo(a.ctx, recID)
		a.post(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			if label != "" {
				a.toast("已重做：" + label)
				a.reloadDetail(recID)
				a.reloadRecordings(false)
			}
		})
	})
}

func (a *App) runSearch(q string) {
	q = strings.TrimSpace(q)
	a.lastSearched = q
	if q == "" {
		a.searchHits = nil
		a.searchOpen = false
		return
	}
	a.searchOpen = true
	projID := a.selectedProject
	a.spawn(func() {
		hits, err := a.svc.Search(a.ctx, projID, q)
		a.post(func() {
			if err != nil {
				return
			}
			a.searchHits = hits
			a.invalidate()
		})
	})
}

func (a *App) jumpToHit(hit model.SearchHit) {
	a.searchOpen = false
	if a.selectedRecID == hit.RecordingID {
		a.player.SeekMs(hit.StartMs, true)
		a.invalidate()
		return
	}
	a.pendingSeekMs = hit.StartMs
	a.hasPendingSk = true
	a.selectRecording(hit.RecordingID)
}

func (a *App) downloadModel(modelID string) {
	mirror := strings.TrimSpace(a.modelsM.mirrorPrefix)
	a.spawn(func() {
		_, err := a.svc.DownloadModel(a.ctx, modelID, mirror)
		a.post(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			a.toast("开始下载本地模型")
			a.reloadJobs()
			a.reloadModelsAndEnv()
		})
	})
}

func (a *App) deleteModel(modelID string) {
	a.spawn(func() {
		err := a.svc.DeleteModel(a.ctx, modelID)
		a.post(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			a.toast("已删除本地模型权重")
			a.reloadModelsAndEnv()
		})
	})
}

func (a *App) cancelJob(jobID string) {
	a.spawn(func() {
		_ = a.svc.CancelJob(a.ctx, jobID)
		a.post(func() {
			a.reloadJobs()
			a.reloadRecordings(false)
			if a.selectedRecID != "" {
				a.reloadDetail(a.selectedRecID)
			}
		})
	})
}

func (a *App) openExportModal() {
	if a.detail == nil || a.detail.ActiveTranscript == nil {
		a.toast("当前录音暂无可导出的逐字稿")
		return
	}
	a.exportM.open = true
	a.refreshExportPreview()
}

func (a *App) currentExportOptions() model.ExportOptions {
	idx := a.exportM.formatIdx
	if idx < 0 || idx >= len(exportFormats) {
		idx = 0
	}
	f := exportFormats[idx]
	return model.ExportOptions{
		Format:            f,
		HighlightedOnly:   a.exportM.hlOnly,
		IncludeNotes:      a.exportM.notes,
		IncludeTimestamps: f == model.ExportMarkdown || f == model.ExportTXT,
	}
}

func (a *App) refreshExportPreview() {
	if a.detail == nil || a.detail.ActiveTranscript == nil {
		a.exportM.preview = ""
		return
	}
	tid := a.detail.ActiveTranscript.Summary.ID
	opts := a.currentExportOptions()
	a.exportM.loading = true
	a.spawn(func() {
		txt, err := a.svc.FormatTranscript(a.ctx, tid, opts)
		a.post(func() {
			a.exportM.loading = false
			if err != nil {
				a.exportM.preview = err.Error()
			} else {
				a.exportM.preview = txt
			}
			a.invalidate()
		})
	})
}

func (a *App) exportCurrentToFile() {
	if a.detail == nil || a.detail.ActiveTranscript == nil {
		return
	}
	tid := a.detail.ActiveTranscript.Summary.ID
	title := a.detail.Recording.Title
	opts := a.currentExportOptions()
	ext := exportFormatExt(opts.Format)
	a.bg(func() {
		path, err := a.savePath(title+"."+ext, ext)
		if err != nil {
			a.post(func() { a.toast(err.Error()) })
			return
		}
		if path == "" {
			return
		}
		err = a.svc.ExportTranscript(a.ctx, tid, opts, path)
		a.post(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			a.exportM.open = false
			a.toast(fmt.Sprintf(sSavedToastFmt, filepath.Base(path)))
		})
	})
}

func (a *App) exportProjectToDir() {
	projID := a.targetImportProjectID()
	opts := a.currentExportOptions()
	a.bg(func() {
		dir, err := a.pickDir()
		if err != nil {
			a.post(func() { a.toast(err.Error()) })
			return
		}
		if dir == "" {
			return
		}
		n, err := a.svc.ExportProject(a.ctx, projID, opts, dir)
		a.post(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			a.exportM.open = false
			a.toast(fmt.Sprintf(sBatchExportFmt, n))
		})
	})
}

// ---- Helpers ----

func (a *App) isModelInstalled(id string) bool {
	for _, m := range a.models {
		if m.Spec.ID == id {
			return m.Installed
		}
	}
	return false
}

func (a *App) installedModelCount() int {
	n := 0
	for _, m := range a.models {
		if m.Installed {
			n++
		}
	}
	return n
}

func (a *App) activeJob() *model.Job {
	for i := range a.jobs {
		if a.jobs[i].State == model.JobRunning || a.jobs[i].State == model.JobQueued {
			return &a.jobs[i]
		}
	}
	return nil
}

func (a *App) activeJobForRecording(recID string) *model.Job {
	for i := range a.jobs {
		if a.jobs[i].RecordingID == recID && (a.jobs[i].State == model.JobRunning || a.jobs[i].State == model.JobQueued) {
			return &a.jobs[i]
		}
	}
	return nil
}

func (a *App) activeJobForModel(modelID string) *model.Job {
	for i := range a.jobs {
		if a.jobs[i].ModelID == modelID && a.jobs[i].Kind == model.JobDownload &&
			(a.jobs[i].State == model.JobRunning || a.jobs[i].State == model.JobQueued) {
			return &a.jobs[i]
		}
	}
	return nil
}

func (a *App) currentPlayingSegment(posMs int64) *model.Segment {
	if a.detail == nil || a.detail.ActiveTranscript == nil {
		return nil
	}
	segs := a.detail.ActiveTranscript.Segments
	for i := range segs {
		if posMs >= segs[i].StartMs && posMs < segs[i].EndMs {
			return &segs[i]
		}
	}
	if len(segs) > 0 && posMs >= segs[len(segs)-1].StartMs {
		return &segs[len(segs)-1]
	}
	return nil
}

func (a *App) toggleSegmentLoop() {
	if a.player.Looping() {
		a.player.SetLoop(false, 0, 0)
		return
	}
	pos, _, _ := a.player.Snapshot()
	seg := a.currentPlayingSegment(pos)
	if seg == nil && a.detail != nil && a.detail.ActiveTranscript != nil && len(a.detail.ActiveTranscript.Segments) > 0 {
		seg = &a.detail.ActiveTranscript.Segments[0]
	}
	if seg == nil {
		a.toast("暂无可循环的句段")
		return
	}
	a.player.SetLoop(true, seg.StartMs, seg.EndMs)
	a.player.SeekMs(seg.StartMs, true)
}

func (a *App) modelSelectLabel(m model.ModelInfo) string {
	if m.Installed {
		return m.Spec.Name
	}
	return m.Spec.Name + " [未下载]"
}

func (a *App) selectedModelLabel() string {
	for _, m := range a.models {
		if m.Spec.ID == a.selectedModelID {
			return a.modelSelectLabel(m)
		}
	}
	return ""
}

func (a *App) selectModelByLabel(lbl string) {
	for _, m := range a.models {
		if a.modelSelectLabel(m) == lbl {
			a.selectedModelID = m.Spec.ID
			return
		}
	}
}

func (a *App) filteredSegments() []model.Segment {
	if a.detail == nil || a.detail.ActiveTranscript == nil {
		return nil
	}
	segs := a.detail.ActiveTranscript.Segments
	q := strings.ToLower(strings.TrimSpace(a.searchQuery))
	var out []model.Segment
	for _, seg := range segs {
		switch a.segFilter {
		case segFilterHighlighted:
			if !seg.Highlighted {
				continue
			}
		case segFilterEdited:
			if !seg.IsEdited() {
				continue
			}
		}
		if q != "" && !strings.Contains(strings.ToLower(seg.EffectiveText()), q) && !strings.Contains(strings.ToLower(seg.Note), q) {
			continue
		}
		out = append(out, seg)
	}
	return out
}

func (a *App) segmentStats() (total, chars, edited, highlighted int) {
	if a.detail == nil || a.detail.ActiveTranscript == nil {
		return 0, 0, 0, 0
	}
	segs := a.detail.ActiveTranscript.Segments
	total = len(segs)
	chars = countTranscriptChars(segs)
	for _, seg := range segs {
		if seg.IsEdited() {
			edited++
		}
		if seg.Highlighted {
			highlighted++
		}
	}
	return
}

func speedIndex(s float64) int {
	idx := slices.IndexFunc(playbackSpeeds, func(v float64) bool {
		d := v - s
		return d > -0.01 && d < 0.01
	})
	if idx < 0 {
		return 1
	}
	return idx
}

func speedLabel(s float64) string {
	switch {
	case s < 0.8:
		return "0.75×"
	case s < 1.1:
		return "1.0×"
	case s < 1.35:
		return "1.25×"
	case s < 1.75:
		return "1.5×"
	default:
		return "2.0×"
	}
}
