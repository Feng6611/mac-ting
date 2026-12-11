// Package model is the frozen contract between Ting's core (SQLite store,
// media preprocessor, worker runner, exporter), the native MyGo UI, the
// in-memory fake service, and the local ASR workers. Only the main agent
// modifies this package, together with docs/PLAN.md.
package model

import (
	"context"
	"errors"
	"strings"
	"time"
)

// RecordingStatus is the lifecycle state of one imported recording.
type RecordingStatus string

const (
	StatusImporting    RecordingStatus = "importing"    // converting to 16kHz PCM WAV and extracting waveform
	StatusImported     RecordingStatus = "imported"     // audio ready, not transcribed yet
	StatusQueued       RecordingStatus = "queued"       // waiting in transcription queue
	StatusTranscribing RecordingStatus = "transcribing" // local ASR worker currently running
	StatusReady        RecordingStatus = "ready"        // at least one transcript version exists
	StatusReviewed     RecordingStatus = "reviewed"     // user marked proofreading complete
	StatusFailed       RecordingStatus = "failed"       // last import or transcription failed
)

// TranscriptStatus is the state of one transcription run for a recording.
type TranscriptStatus string

const (
	TranscriptRunning  TranscriptStatus = "running"
	TranscriptDone     TranscriptStatus = "done"
	TranscriptFailed   TranscriptStatus = "failed"
	TranscriptCanceled TranscriptStatus = "canceled"
)

// Project groups related field-research recordings (e.g. "社区调研", "商户访谈").
type Project struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	RecordingCount int       `json:"recordingCount"`
	CreatedAt      time.Time `json:"createdAt"`
}

// Recording is one imported audio/video item in the library.
type Recording struct {
	ID                 string          `json:"id"`
	ProjectID          string          `json:"projectId"`
	Title              string          `json:"title"`
	SourcePath         string          `json:"sourcePath"`         // original file path at import time
	AudioPath          string          `json:"audioPath"`          // managed 16kHz mono 16-bit PCM WAV path
	DurationMs         int64           `json:"durationMs"`         // milliseconds, 0 while importing
	SampleRate         int             `json:"sampleRate"`         // 16000 for managed WAV
	Waveform           []float32       `json:"waveform,omitempty"` // normalized [0,1] peak bins for waveform bar
	Status             RecordingStatus `json:"status"`
	ActiveTranscriptID string          `json:"activeTranscriptId,omitempty"`
	Note               string          `json:"note"`
	LastError          string          `json:"lastError,omitempty"`
	CreatedAt          time.Time       `json:"createdAt"`
	UpdatedAt          time.Time       `json:"updatedAt"`
}

// RecordingSummary is the sidebar list row for a recording.
type RecordingSummary struct {
	ID                 string          `json:"id"`
	ProjectID          string          `json:"projectId"`
	Title              string          `json:"title"`
	DurationMs         int64           `json:"durationMs"`
	Status             RecordingStatus `json:"status"`
	ActiveTranscriptID string          `json:"activeTranscriptId,omitempty"`
	ActiveModelName    string          `json:"activeModelName,omitempty"`
	TranscriptCount    int             `json:"transcriptCount"`
	Progress           int             `json:"progress"` // 0-100 while transcribing
	LastError          string          `json:"lastError,omitempty"`
	CreatedAt          time.Time       `json:"createdAt"`
	UpdatedAt          time.Time       `json:"updatedAt"`
}

// RecordingFilter queries recordings for the sidebar.
type RecordingFilter struct {
	ProjectID string            `json:"projectId,omitempty"` // empty = all projects
	Status    []RecordingStatus `json:"status,omitempty"`
	Query     string            `json:"query,omitempty"` // matches recording title or note
}

// RecordingPatch updates user-editable fields on a recording. Nil fields are untouched.
type RecordingPatch struct {
	Title     *string          `json:"title,omitempty"`
	ProjectID *string          `json:"projectId,omitempty"`
	Note      *string          `json:"note,omitempty"`
	Status    *RecordingStatus `json:"status,omitempty"` // typically StatusReady or StatusReviewed
}

// TranscriptSummary describes one model's transcription version of a recording.
type TranscriptSummary struct {
	ID           string           `json:"id"`
	RecordingID  string           `json:"recordingId"`
	ModelID      string           `json:"modelId"`
	ModelName    string           `json:"modelName"`
	Engine       string           `json:"engine"`
	Status       TranscriptStatus `json:"status"`
	SegmentCount int              `json:"segmentCount"`
	EditedCount  int              `json:"editedCount"`
	ElapsedMs    int64            `json:"elapsedMs"`
	Error        string           `json:"error,omitempty"`
	CreatedAt    time.Time        `json:"createdAt"`
}

// Segment is one timestamped utterance in a transcript.
// OriginalText is the immutable ASR output; EditedText stores the person's
// manual override (empty means unedited). Speaker is reserved for v0.2.
type Segment struct {
	ID           string `json:"id"`
	TranscriptID string `json:"transcriptId"`
	Seq          int    `json:"seq"`
	StartMs      int64  `json:"startMs"`
	EndMs        int64  `json:"endMs"`
	OriginalText string `json:"originalText"`
	EditedText   string `json:"editedText,omitempty"`
	Highlighted  bool   `json:"highlighted"`
	Note         string `json:"note,omitempty"`
	Speaker      string `json:"speaker,omitempty"` // reserved for v0.2 speaker diarization
}

// EffectiveText returns EditedText when set, otherwise OriginalText.
func (s Segment) EffectiveText() string {
	if s.EditedText != "" {
		return s.EditedText
	}
	return s.OriginalText
}

// IsEdited reports whether the user has overridden OriginalText.
func (s Segment) IsEdited() bool {
	return s.EditedText != "" && s.EditedText != s.OriginalText
}

// SegmentPatch updates a single segment. Nil fields are untouched.
// Set RevertText=true to clear EditedText and restore OriginalText.
type SegmentPatch struct {
	EditedText  *string `json:"editedText,omitempty"`
	RevertText  bool    `json:"revertText,omitempty"`
	Highlighted *bool   `json:"highlighted,omitempty"`
	Note        *string `json:"note,omitempty"`
}

// TranscriptDetail holds a transcript summary together with all its segments in Seq order.
type TranscriptDetail struct {
	Summary  TranscriptSummary `json:"summary"`
	Segments []Segment         `json:"segments"`
}

// RecordingDetail is everything the main workspace needs for the selected recording.
type RecordingDetail struct {
	Recording        Recording           `json:"recording"`
	Transcripts      []TranscriptSummary `json:"transcripts"` // newest first
	ActiveTranscript *TranscriptDetail   `json:"activeTranscript,omitempty"`
}

// SearchHit is one full-text match across transcripts.
type SearchHit struct {
	RecordingID    string `json:"recordingId"`
	RecordingTitle string `json:"recordingTitle"`
	ProjectID      string `json:"projectId"`
	TranscriptID   string `json:"transcriptId"`
	SegmentID      string `json:"segmentId"`
	StartMs        int64  `json:"startMs"`
	EndMs          int64  `json:"endMs"`
	Text           string `json:"text"`
}

// ExportFormat controls the output layout for copy/export.
type ExportFormat string

const (
	ExportMarkdown          ExportFormat = "markdown"       // headings + [mm:ss] timestamps + paragraphs
	ExportMarkdownPlain     ExportFormat = "markdown-plain" // clean paragraphs without timestamps, ready for LLM/notes
	ExportTXT               ExportFormat = "txt"            // plain text lines
	ExportSRT               ExportFormat = "srt"            // SubRip subtitles
	ExportJSON              ExportFormat = "json"           // structured JSON
)

// ExportOptions configures transcript formatting and file export.
type ExportOptions struct {
	Format            ExportFormat `json:"format"`
	HighlightedOnly   bool         `json:"highlightedOnly"`
	IncludeNotes      bool         `json:"includeNotes"`
	IncludeTimestamps bool         `json:"includeTimestamps"` // applies to markdown/txt; defaults true for markdown
}

// EventKind categorizes live backend updates pushed to subscribers.
type EventKind string

const (
	EventRecordingsChanged EventKind = "recordings" // list or recording status changed
	EventTranscriptUpdated EventKind = "transcript" // new streamed segment or edited segment
	EventJobUpdated        EventKind = "job"        // job progress/state changed
	EventModelsChanged     EventKind = "models"     // model installed/deleted
)

// Event is pushed asynchronously when background jobs or mutations finish.
type Event struct {
	Kind         EventKind `json:"kind"`
	RecordingID  string    `json:"recordingId,omitempty"`
	TranscriptID string    `json:"transcriptId,omitempty"`
	JobID        string    `json:"jobId,omitempty"`
	ModelID      string    `json:"modelId,omitempty"`
}

var (
	ErrNotFound         = errors.New("ting: not found")
	ErrModelNotReady    = errors.New("ting: local model is not downloaded yet")
	ErrAudioNotReady    = errors.New("ting: recording audio is still importing or failed")
	ErrLastProject      = errors.New("ting: cannot delete the last project")
	ErrJobAlreadyActive = errors.New("ting: a matching job is already active")
	ErrUnsupportedFile  = errors.New("ting: unsupported audio or video file")
)

// SupportedExtensions lists audio/video file extensions accepted by ImportFiles.
var SupportedExtensions = map[string]bool{
	".wav":  true,
	".mp3":  true,
	".m4a":  true,
	".aac":  true,
	".flac": true,
	".ogg":  true,
	".opus": true,
	".aiff": true,
	".aif":  true,
	".caf":  true,
	".amr":  true,
	".wma":  true,
	".mp4":  true,
	".mov":  true,
	".m4v":  true,
	".3gp":  true,
	".mkv":  true,
	".webm": true,
}

// IsSupportedMediaExt reports whether ext (with leading dot, case-insensitive) is supported.
func IsSupportedMediaExt(ext string) bool {
	return SupportedExtensions[strings.ToLower(ext)]
}

// Service is the complete backend contract for Ting. Every method must be safe
// to call concurrently from any goroutine. The UI invokes slow methods off the
// UI thread and publishes results via Window.Update.
type Service interface {
	// Projects
	Projects(ctx context.Context) ([]Project, error)
	CreateProject(ctx context.Context, name string) (Project, error)
	RenameProject(ctx context.Context, id, name string) (Project, error)
	DeleteProject(ctx context.Context, id string) error

	// Recordings
	Recordings(ctx context.Context, f RecordingFilter) ([]RecordingSummary, error)
	Recording(ctx context.Context, id string) (RecordingDetail, error)
	// ImportFiles accepts file paths and/or directory paths (scanned recursively
	// for SupportedExtensions). It creates recordings immediately and runs
	// audio normalization + waveform extraction in background jobs.
	ImportFiles(ctx context.Context, projectID string, paths []string) ([]RecordingSummary, error)
	UpdateRecording(ctx context.Context, id string, p RecordingPatch) (Recording, error)
	DeleteRecording(ctx context.Context, id string) error

	// Transcripts & proofreading
	Transcript(ctx context.Context, transcriptID string) (TranscriptDetail, error)
	SetActiveTranscript(ctx context.Context, recordingID, transcriptID string) error
	DeleteTranscript(ctx context.Context, transcriptID string) error
	UpdateSegment(ctx context.Context, segmentID string, p SegmentPatch) (Segment, error)
	// Undo and Redo replay user edits (UpdateSegment, UpdateRecording) for one recording.
	// Returns a short Chinese description of the undone/redone action, or "" if empty.
	Undo(ctx context.Context, recordingID string) (string, error)
	Redo(ctx context.Context, recordingID string) (string, error)

	// Full-text search across active transcripts (empty projectID = all projects).
	Search(ctx context.Context, projectID, query string) ([]SearchHit, error)

	// Local models & environment
	Environment(ctx context.Context) (EnvStatus, error)
	Models(ctx context.Context) ([]ModelInfo, error)
	DownloadModel(ctx context.Context, modelID, mirrorPrefix string) (Job, error)
	DeleteModel(ctx context.Context, modelID string) error

	// Background jobs (import, transcribe, model download)
	StartTranscribe(ctx context.Context, recordingID, modelID string) (Job, error)
	Jobs(ctx context.Context) ([]Job, error)
	CancelJob(ctx context.Context, jobID string) error

	// Export
	FormatTranscript(ctx context.Context, transcriptID string, opts ExportOptions) (string, error)
	ExportTranscript(ctx context.Context, transcriptID string, opts ExportOptions, path string) error
	ExportProject(ctx context.Context, projectID string, opts ExportOptions, dirPath string) (int, error)

	// Subscribe registers a non-blocking callback for live backend updates.
	Subscribe(fn func(Event)) (unsubscribe func())

	Close() error
}
