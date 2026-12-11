package model

import "time"

// ModelAsset is one downloadable artifact required by a local ASR model.
type ModelAsset struct {
	ID         string   `json:"id"`                   // e.g. "silero-vad", "sensevoice-small-int8"
	Kind       string   `json:"kind"`                 // "vad", "asr", "punctuation"
	URL        string   `json:"url"`                  // canonical upstream download URL
	Archive    string   `json:"archive"`              // "none" or "tar.bz2"
	TargetDir  string   `json:"targetDir"`            // relative dir under modelsDir
	CheckFiles []string `json:"checkFiles"`           // relative files that must exist when installed
	SizeMB     int      `json:"sizeMb"`               // approximate size for UI display
}

// ModelSpec is one entry in workers/models.json.
type ModelSpec struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Engine      string       `json:"engine"`      // "sherpa-onnx"
	Recognizer  string       `json:"recognizer"`  // "sense-voice", "paraformer"
	Description string       `json:"description"` // short Chinese summary for UI
	Recommended bool         `json:"recommended"`
	Languages   []string     `json:"languages"`
	IntelReady  bool         `json:"intelReady"` // works on Intel Mac (x86_64) as well as Apple Silicon
	SizeMB      int          `json:"sizeMb"`     // total approximate download size
	Assets      []ModelAsset `json:"assets"`
	// Relative paths inside modelsDir used by the worker to instantiate the recognizer.
	VADModelPath   string `json:"vadModelPath"`
	ASRModelPath   string `json:"asrModelPath"`
	TokensPath     string `json:"tokensPath"`
	PunctModelPath string `json:"punctModelPath,omitempty"` // optional offline CT-Transformer punctuation model
	UseITN         bool   `json:"useItn,omitempty"`         // SenseVoice inverse text normalization + built-in punctuation
}

// ModelRegistry is the root schema of workers/models.json.
type ModelRegistry struct {
	Version int         `json:"version"`
	Models  []ModelSpec `json:"models"`
}

// ModelInfo combines a ModelSpec with live installation state on this Mac.
type ModelInfo struct {
	Spec        ModelSpec `json:"spec"`
	Installed   bool      `json:"installed"`
	DiskBytes   int64     `json:"diskBytes"`
	Downloading bool      `json:"downloading"`
	Progress    int       `json:"progress"` // 0-100 while downloading
}

// EnvStatus reports local runtime readiness for audio conversion and ASR.
type EnvStatus struct {
	Arch              string `json:"arch"` // "arm64" or "amd64"
	AudioDecoderAvailable bool   `json:"audioDecoderAvailable"`
	AudioDecoder        string `json:"audioDecoder,omitempty"`
	UVAvailable       bool   `json:"uvAvailable"`
	PythonPath        string `json:"pythonPath,omitempty"`
	SherpaAvailable   bool   `json:"sherpaAvailable"`
	SherpaVersion     string `json:"sherpaVersion,omitempty"`
	ModelsDir         string `json:"modelsDir"`
	WorkersDir        string `json:"workersDir"`
	Error             string `json:"error,omitempty"`
}

// JobKind identifies a background job.
type JobKind string

const (
	JobImport     JobKind = "import"
	JobTranscribe JobKind = "transcribe"
	JobDownload   JobKind = "download"
)

// JobState is the lifecycle state of a background job.
type JobState string

const (
	JobQueued   JobState = "queued"
	JobRunning  JobState = "running"
	JobDone     JobState = "done"
	JobFailed   JobState = "failed"
	JobCanceled JobState = "canceled"
)

// Job represents one tracked background operation.
type Job struct {
	ID           string     `json:"id"`
	Kind         JobKind    `json:"kind"`
	State        JobState   `json:"state"`
	Title        string     `json:"title"`                  // user-facing Chinese label
	Stage        string     `json:"stage"`                  // current phase message
	Progress     int        `json:"progress"`               // 0-100
	RecordingID  string     `json:"recordingId,omitempty"`
	TranscriptID string     `json:"transcriptId,omitempty"`
	ModelID      string     `json:"modelId,omitempty"`
	Error        string     `json:"error,omitempty"`
	StartedAt    time.Time  `json:"startedAt"`
	FinishedAt   *time.Time `json:"finishedAt,omitempty"`
}

// WorkerEvent is one JSONL line written to stdout by workers/asr_worker.py.
// Type values:
//   - "status":   Stage, Message
//   - "progress": Done, Total, Percent, File, Downloaded, TotalBytes, Message
//   - "segment":  Seq, StartMs, EndMs, Text
//   - "done":     ElapsedMs, SegmentCount
//   - "error":    Code, Message
type WorkerEvent struct {
	Type         string `json:"type"`
	Stage        string `json:"stage,omitempty"`
	Message      string `json:"message,omitempty"`
	Done         int    `json:"done,omitempty"`
	Total        int    `json:"total,omitempty"`
	Percent      int    `json:"percent,omitempty"`
	File         string `json:"file,omitempty"`
	Downloaded   int64  `json:"downloaded,omitempty"`
	TotalBytes   int64  `json:"totalBytes,omitempty"`
	Seq          int    `json:"seq,omitempty"`
	StartMs      int64  `json:"startMs,omitempty"`
	EndMs        int64  `json:"endMs,omitempty"`
	Text         string `json:"text,omitempty"`
	ElapsedMs    int64  `json:"elapsedMs,omitempty"`
	SegmentCount int    `json:"segmentCount,omitempty"`
	Code         string `json:"code,omitempty"`
}
