# 听录（Ting）v0.1 方案

日期：2026-12-10。目标：基于 MyGo 原生 UI 打造一款**面向中文调研录音的本地版“飞书妙记”**，兼顾 Apple Silicon（`arm64`）与 Intel Mac（`amd64`）。

## 范围与取舍（v0.1 极简闭环）

| 主题 | v0.1 决定 | 留待 v0.2 |
|---|---|---|
| 界面 | **MyGo 原生 UI**（`github.com/egoist/mygo v0.10.0`），三栏布局，简体中文，浅色/深色适配 | 独立菜单栏快速录音 |
| 架构兼容 | Go 全程 `CGO_ENABLED=0`（支持 `darwin/arm64` 与 `darwin/amd64`）；离线 ASR 基于 `sherpa-onnx`（ONNX Runtime CPU，Intel Mac 与 M 系列原生可用） | Apple Silicon 专属 MLX 模型（Qwen3-ASR / mlx-whisper）作为扩展引擎接入 |
| 导入与音频 | 支持拖入/选文件/选文件夹批量导入常见音视频；macOS 原生 `afconvert` 解码 + Go 统一转成受管 16kHz 单声道 16-bit PCM WAV 并预提取 200 段波形峰值 | 实时麦克风录制 |
| 多模型转写 | 内置 `SenseVoice-Small Int8`（默认，内置标点+ITN）、`Paraformer-zh 2024`（配 CT-Transformer 中文标点）、`Paraformer-zh Small Int8`；共用 `Silero VAD` 长音频自然断句。同一录音支持切换多模型重跑并保留多版本对比 | 说话人分离（Pyannote + CAM++）、热词词典 |
| 音文联动校对 | `mygo/audio` 流式播放、精准 `Seek`、WSOLA **变速不变调（0.75×–2.0×）**、快进/快退 5s、单句循环；点击时间戳跳播、播放高亮跟随、行内修订文字（保留原稿可一键恢复）、重点星标与批注、`⌘Z / ⇧⌘Z` 撤销重做 | 段落合并与拆分 |
| 检索与导出 | 当前录音内定位 + 跨录音全文检索；一键复制或原子导出为 Markdown（带时间戳 / 纯段落）、TXT、SRT、JSON，支持整项目批量导出 | 本地/API 大模型自动总结纪要 |

## 数据正确性原则

1. **人工校对永不丢失**：每条 `Segment` 独立保存 `original_text`（模型原稿）和 `edited_text`（人工修订）；重跑其他模型会创建新的 `Transcript` 版本，不会覆写任何已有版本的人工修改。
2. **受管音频防失联**：导入后转换为受管 16kHz mono PCM WAV，既保证 `mygo/audio` 100% 无缝解码与毫秒级精确 Seek，又保证原文件移动后录音仍可播放和重跑。
3. **串行队列防卡死**：后台转写任务串行执行，避免在 Intel Mac 或 16GB 内存机器上并发推理导致卡顿或 OOM；任务支持随时取消。

## 数据模型（SQLite，WAL，`modernc.org/sqlite`）

- `projects(id, name, created_at)` — 默认存在一个「默认调研」项目。
- `recordings(id, project_id, title, source_path, audio_path, duration_ms, sample_rate, waveform_json, status, active_transcript_id, note, last_error, created_at, updated_at)`
- `transcripts(id, recording_id, model_id, model_name, engine, status, elapsed_ms, error, created_at)`
- `segments(id, transcript_id, seq, start_ms, end_ms, original_text, edited_text, highlighted, note, speaker)` — 索引 `(transcript_id, seq)`。
- `undo_log(id, recording_id, action_label, before_json, after_json, undone, created_at)` — 支持单录音维度的撤销/重做栈。

## Worker 协议

主程序通过独立进程启动应用包内的 `ting-asr`。Worker 通过 purego 加载同目录的 sherpa-onnx v2.0.4 C API 和 ONNX Runtime。stdout 输出 JSONL（任务事件对应 `model.WorkerEvent`），原生日志写入 stderr。

- `check-env`：返回运行环境 JSON（`arch`、`sherpaAvailable`、`sherpaVersion`，探测失败时包含 `error`）。
- `download --model-id <id> --models-dir <dir> --registry <models.json> [--mirror <prefix>]`：下载缺失资产并原子解压，流式输出 `status` / `progress` / `done` / `error`。
- `transcribe --audio <wav> --model-id <id> --models-dir <dir> --registry <models.json> [--threads N]`：使用 Silero VAD 对长音频切段并逐段识别，每完成一段立刻输出 非空 `segment` 文本和 `progress`，最后输出 `done`。

下载使用模型目录级锁，确保多个进程共享的资源只安装一次。文件通过 `checkFiles` 校验后才发布，重装压缩包时用原子目录交换保留失败前的模型。取消下载会清理暂存文件，取消转写会终止子进程。

MyGo 将 `workers/models.json` 打包至 `Contents/Resources/models.json`，将 universal helper 和动态库打包至 `Contents/Resources/ting-asr/` 并签署其中的代码。应用环境状态保留旧契约中的 `UVAvailable=false` 与空 `PythonPath`。

## 分工与写入边界

| 阶段 | 负责方 | 写入范围 | 依赖 |
|---|---|---|---|
| 0 | 主 agent（监工） | `go.mod`、`mygo.json`、`AGENTS.md`、`docs/PLAN.md`、`internal/model/`、`internal/fake/`、`workers/models.json` | — |
| 1a | Codex-Core | `internal/store/`、`internal/media/`、`internal/runner/`、`internal/core/` | 冻结契约 `internal/model/` |
| 1b | Codex-Worker | `cmd/ting-asr/`、`internal/sherpa/`、`workers/README.md` | `internal/model/protocol.go`、`workers/models.json` |
| 1c | Codex-UI | `main.go`、`internal/ui/` | 冻结契约 `internal/model/` + `internal/fake/` |
| 2 | 主 agent（监工） | 合并验证、`CGO_ENABLED=0` 双架构编译、`go tool mygo vet .`、真实中文音频端到端实测、浅色/深色截图自审 | 1a–1c |

## 验收标准

1. `CGO_ENABLED=0 go build ./...` 与 `CGO_ENABLED=0 GOARCH=amd64 go build ./...` 全部通过（确保 Intel Mac 编译兼容）。
2. `CGO_ENABLED=0 go test ./...`、`CGO_ENABLED=0 go vet ./...` 与 `go tool mygo vet .` 全部通过。
3. 端到端真机测试：生成真实中文语音录音，经 `ImportFiles` → `DownloadModel(sensevoice-small-int8)` → `StartTranscribe` 成功输出准确带标点的中文分段文本，修订文字后重跑另一模型不覆盖修订，`Undo`/`Redo` 正常，导出 Markdown/TXT/SRT 原子落盘且内容准确。
4. 界面验收：浅色与深色模式截图检查三栏对齐、波形播放器、逐字稿校对区、版本切换、模型管理弹窗与导出弹窗无遮挡错位。
