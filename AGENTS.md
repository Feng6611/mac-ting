# 听录（Ting）

面向中文调研录音的本地语音转文字与音文校对工具（本地版“飞书妙记”），使用 MyGo 原生 UI（`github.com/egoist/mygo`）和纯本地离线 ASR 模型，同时兼容 Apple Silicon（`darwin/arm64`）与 Intel Mac（`darwin/amd64`）。

当前方案见 `docs/PLAN.md`。

## 工程约束

- **契约冻结**：`internal/model/` 是 core、ui、fake 与 workers 之间的唯一契约；只有主 agent 可以修改契约，子 agent 不得单方面改动 `internal/model/`。
- **模块划分**：
  - `internal/model/`：数据模型、`Service` 接口、Worker JSONL 协议与模型注册表结构。
  - `internal/store/`：SQLite 存储（`modernc.org/sqlite`，WAL，纯 Go 无 cgo）。
  - `internal/media/`：macOS 原生音频解码（`afconvert`）、Go 音频归一化（16kHz mono 16-bit PCM WAV）与波形峰值提取。
  - `internal/runner/`：本地 ASR Worker 调度、模型管理与后台任务队列。
  - `internal/core/`：`model.Service` 真实实现与多格式导出器。
  - `internal/fake/`：`model.Service` 内存假实现（`TING_FAKE=1`），含中文调研样例数据与可播放测试音频。
  - `internal/ui/`：MyGo 原生三栏界面与 `mygo/audio` 音文联动播放器。
  - `cmd/ting-asr/` 与 `internal/sherpa/`：Go 子进程、模型下载，以及通过 purego 调用 sherpa-onnx C API。
  - `workers/models.json`：应用和子进程共用的模型注册表。
- **MyGo 规范**：用法查已固定版本源码 `go list -m -f '{{.Dir}}' github.com/egoist/mygo` 及其 `docs/ui/`、`docs/audio.md`；严格遵守 `.agents/skills/mygo-maintenance/SKILL.md`。
- **零 CGO 与跨架构**：全程保持 `CGO_ENABLED=0`，确保同时支持 `GOARCH=arm64` 与 `GOARCH=amd64`（Intel Mac）。
- **常用验证命令**：
  - `CGO_ENABLED=0 go build ./...`
  - `CGO_ENABLED=0 GOARCH=amd64 go build ./...`
  - `CGO_ENABLED=0 go test ./...`
  - `go tool mygo vet .`
  - 准备开发运行库和子进程：`CGO_ENABLED=0 sh scripts/build-asr.sh`
  - 开发运行：`TING_FAKE=1 go tool mygo dev`（样例数据）或 `go tool mygo dev`（真实数据）
  - 打包：`CGO_ENABLED=0 go tool mygo build -platform darwin/universal`
  - Worker 测试：`CGO_ENABLED=0 go test ./cmd/ting-asr ./internal/sherpa ./internal/runner`
