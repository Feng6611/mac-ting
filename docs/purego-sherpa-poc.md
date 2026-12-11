# Ting 用 purego 运行 sherpa-onnx

本文记录 c5fa68b 的 PoC 和当时的 Python 对照实验。当前 worker 的构建和运行步骤见 [workers/README.md](../workers/README.md)。

**可以进入迁移验证。** Go CLI 在 Apple Silicon 原生与 Rosetta x86_64 下均以 `CGO_ENABLED=0` 完成 Silero VAD + SenseVoice-Small int8 转写。原生 arm64 的全部段事件与 Python worker 一致。Rosetta 与原生版切段一致，部分识别文字有差异。正式发布仍需验证签名后的应用包和实体 Intel Mac。

## 实现

`internal/sherpa` 通过 purego v0.11.1 加载 sherpa-onnx C API v2.0.4，先检查运行库版本，再绑定所需符号。识别走 CPU、`greedy_search`、`language=auto`、ITN 开启，线程数取逻辑 CPU 数并限制在 1–4。Silero 用单线程、512 采样点窗口、0.5 阈值、0.45 秒最短静音、0.25 秒最短语音和 120 秒 VAD 缓冲。

Go 逐窗口读取 16 kHz 单声道 PCM16 WAV，按 Python worker 的规则补齐末尾窗口、flush 并去掉段尾的补零。超过 25 秒的 VAD 段继续切分。30 秒以内有非零采样且 VAD 未检出语音时，回退到整段识别。所有切段完成后逐段解码，移除控制标签并跳过空文本。CLI 输出 `segment`（`seq`、`startMs`、`endMs`、`text`）和 `done`（`elapsedMs`、`segmentCount`），零起点也显式写出。样例直接使用仓库登记的 int8 模型、tokens 和 VAD 文件路径。

## 复现

从仓库根目录运行。模型、动态库和测试音频均可原地读取。

```sh
export CGO_ENABLED=0 GOCACHE=/private/tmp/ting-purego-gocache GOPROXY=off
export TING_SHERPA_LIB=/private/tmp/ting-sherpa/sherpa-onnx-v2.0.4-osx-universal2-shared-no-tts-lib/lib
models_dir="$HOME/Library/Application Support/Ting/models"
cases_dir=/private/tmp/ting-sherpa/cases

GOARCH=arm64 go build -o /private/tmp/ting-sherpa-arm64 ./cmd/sherpa-poc
GOARCH=amd64 go build -o /private/tmp/ting-sherpa-amd64 ./cmd/sherpa-poc

for clip in c1 c5 c6; do
  /usr/bin/time /usr/bin/arch -arm64 /private/tmp/ting-sherpa-arm64 \
    --lib-dir "$TING_SHERPA_LIB" --models-dir "$models_dir" --audio "$cases_dir/$clip.wav"
  /usr/bin/time /usr/bin/arch -x86_64 /private/tmp/ting-sherpa-amd64 \
    --lib-dir "$TING_SHERPA_LIB" --models-dir "$models_dir" --audio "$cases_dir/$clip.wav"
  UV_PROJECT_ENVIRONMENT="$HOME/Library/Application Support/Ting/venv" \
    UV_OFFLINE=1 UV_NO_CACHE=1 UV_PYTHON_DOWNLOADS=never PYTHONDONTWRITEBYTECODE=1 \
    /usr/bin/time uv run --project workers --no-sync python workers/asr_worker.py transcribe \
    --model-id sensevoice-small-int8 --registry workers/models.json \
    --models-dir "$models_dir" --audio "$cases_dir/$clip.wav"
done
```

Python 基线使用预装的 arm64 sherpa-onnx 2.0.4。加 `--no-sync` 直接使用现有虚拟环境，保持其内容不变。

## 实测结果

Apple Silicon，macOS 26.1，Go 1.27.4。每项各起一个新进程，顺序为 Go arm64、Python arm64、Go amd64，各自依次跑 c1、c5、c6。墙钟时间包含进程启动与退出，表中括号为 `done.elapsedMs`，包含加载模型、VAD 和解码。每项只采样一次，动态库冷启动与 Rosetta 翻译缓存会影响耗时。

| 音频 | 段数（三组相同） | Go arm64 墙钟（内部 ms） | Go amd64 / Rosetta 墙钟（内部 ms） | Python arm64 墙钟（内部 ms） | CER Go arm64 / Go amd64 / Python |
| --- | ---: | ---: | ---: | ---: | --- |
| c1，约 13 秒 | 1 | 3.220 s（2720） | 7.207 s（6241） | 1.237 s（1004） | 3.70% / 3.70% / 3.70% |
| c5，约 160 秒 | 11 | 6.296 s（6255） | 12.375 s（12316） | 4.035 s（3896） | 10.85% / 10.56% / 10.85% |
| c6，约 13 秒，前 3 秒静音并带噪声 | 1 | 0.775 s（741） | 1.644 s（1587） | 0.796 s（670） | 7.32% / 4.88% / 7.32% |

CER 用随样本提供的 `cer.py` 的归一化和 Levenshtein 距离。将 JSONL 中的段文本按顺序拼接，再除以对应参考文本的归一化字符数。c1、c5、c6 的参考长度分别为 54、682、41。Go arm64 与 Python 的段事件逐字段相同。Go amd64 的所有段序号和时间戳相同，c5 的第 5、11 段及 c6 的第 1 段文字有差异。

## 构建和测试

- `CGO_ENABLED=0 go build ./...`、`CGO_ENABLED=0 GOARCH=amd64 go build ./...`、`CGO_ENABLED=0 go test ./...`、`go vet ./internal/sherpa ./cmd/sherpa-poc` 和 `go tool mygo vet .` 均通过。两库和两个 CLI 的架构由 `file` 确认。
- 未设 `TING_SHERPA_LIB` 时 C API 集成测试会跳过。设定后，`go test -count=1 -v ./internal/sherpa` 和 `GOARCH=amd64 go test -count=1 -exec '/usr/bin/arch -x86_64' -v ./internal/sherpa` 都通过，c1 转写结果包含汉字。
- 用临时测试在同一个原生 arm64 进程内执行 12 轮打开、分别转写 c1 与 c6、检查预先取消的调用、重复关闭。全程无崩溃。沙箱禁止调用 `ps` 采集该进程的 RSS，本次未做 native heap 泄漏分析。

## ABI 与资源边界

- 两个架构都按 Darwin 64 位 ABI 映射 `c-api.h`。配置结构保留未使用的模型字段和嵌套顺序。C `int32_t`、`int64_t`、`float`、指针分别映射到对应宽度。VAD 句段的 `start` 是 `int64_t`，VAD 构造的缓冲秒数是 `float`。用 Clang 从提供的头文件导出两种目标的结构尺寸、对齐和字段偏移，再和 Go 实测对照。arm64 和 amd64 各有 31 个结构的尺寸、对齐及 150 个字段偏移完全吻合。识别配置、VAD 配置和 VAD 句段的尺寸分别为 640、88、24 字节。
- 构造调用期间保留 NUL 结尾的字符串及其 Go 配置，返回前由 C API 复制。VAD 段样本和解码文本在释放 C 结果前复制到 Go。VAD、句段快照、stream、识别结果、recognizer、dylib 都有对应的销毁或关闭。一个 recognizer 串行使用，每次转写新建 VAD。回调同步执行，不能重入同一个 recognizer。
- Go 可在音频窗口和解码段之间响应取消。正在执行的 C 解码调用须等其返回。native 崩溃或主动退出会影响所在进程，因此迁移初期保留子进程隔离。转写前会收集全文件的 VAD 段样本，长录音的样本占用需要单独压测。

## 动态库与应用签名

- `otool -L` 显示 C API 依赖 `@rpath/libonnxruntime.dylib`，两种 slice 的 `LC_RPATH` 都包含 `@loader_path`。将两个 dylib 放在同一目录，按绝对路径 `Dlopen` C API 后 dyld 会加载 ONNX Runtime，无需预加载或设置 `DYLD_LIBRARY_PATH`。两库均为 Universal2，约 70 MiB，另附的 C++ API 库不参与此调用。两库合并后的最低版本声明为 x86_64 macOS 10.15、arm64 macOS 11.0，实际最低支持版本还要结合 Go 和应用构建验证。
- App 打包建议将 dylib 放在 `Contents/Frameworks`，模型及注册表等数据放在 `Contents/Resources` 或按现有安装机制保存在用户模型目录。只要两库同目录，`Contents/Resources` 下也能解析相对依赖，但发行时 dylib 应作为嵌套代码管理。通过 bundle 路径定位，打包时检查两个 slice 和依赖。
- 提供的 dylib 为 ad hoc 签名。发行构建应先用同一 Team ID 签好两个 dylib 和 helper，再签外层应用，并验证 hardened runtime 的 library validation。Developer ID 分发还要对最终产物做公证和 stapling，并在干净机器上验证带隔离属性的下载产物可通过 Gatekeeper 冷启动。CLI 实验仅验证了本机临时目录下的加载。

## 迁移顺序

1. 将 PoC 扩展成应用同包分发的 Go worker，沿用 JSONL、进度、取消和错误码，先把 SenseVoice 接入现有 runner。保留子进程，以便中断解码并隔离 ONNX Runtime 崩溃。覆盖短音频回退、长录音内存、错误模型、取消、重试和反复调用。
2. 移植 Paraformer、CT-Transformer 标点与模型下载。继续读模型注册表，复用已安装模型路径，保留镜像、下载进度、共享下载锁、校验、失败回滚和原子安装，补上对应回归测试。按应用支持范围，在 Apple Silicon 和实体 Intel Mac 验证签名、公证、Gatekeeper 与应用内运行。
3. 等支持的模型与下载功能切换完成并经过发布验证，再删 `workers/asr_worker.py`、`workers/pyproject.toml`、`workers/uv.lock` 和已迁移的 Python 测试。同步移除 runner 的 Python/uv 查找与虚拟环境路径、`TING_PYTHON`、相关环境探测、UI 提示及文档安装说明。`workers/models.json` 继续供 Go worker 使用。旧虚拟环境的清理应另行处理，避免误删用户的模型目录。
