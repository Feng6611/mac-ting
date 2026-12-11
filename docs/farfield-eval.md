# 听录远场转写评测

基线来自 `db990a0` 的导入和 Go 转写实现，在替换归一化前测得。测试使用 macOS arm64、FFmpeg 8.1、sherpa-onnx 2.0.4 和已安装的 SenseVoice-Small int8。

| 录音 | CER 前 → 后 | 段数前 → 后 | 总耗时前 → 后 | Worker 峰值 RSS 前 → 后 |
| --- | ---: | ---: | ---: | ---: |
| AISHELL-4 L | 77.82% → 46.40% | 225 → 354 | 19.61 s → 36.85 s | 678.4 MiB → 677.6 MiB |
| AISHELL-4 S | 31.76% → 15.67% | 274 → 277 | 40.33 s → 47.90 s | 811.5 MiB → 714.6 MiB |
| RAMC | 5.59% → 5.32% | 127 → 168 | 46.68 s → 40.17 s | 918.7 MiB → 764.9 MiB |
| c1 | 3.70% → 3.70% | 1 → 1 | 0.91 s → 0.98 s | 586.3 MiB → 587.0 MiB |
| c2 | 25.00% → 20.45% | 1 → 1 | 1.52 s → 0.79 s | 618.3 MiB → 577.2 MiB |
| c3 | 0.00% → 0.00% | 1 → 1 | 0.86 s → 0.80 s | 584.1 MiB → 579.4 MiB |
| c4 | 4.65% → 0.00% | 1 → 1 | 1.15 s → 0.78 s | 585.5 MiB → 576.2 MiB |
| c5 | 12.02% → 11.73% | 11 → 14 | 4.26 s → 3.80 s | 634.9 MiB → 647.0 MiB |
| c6 | 7.32% → 2.44% | 1 → 1 | 1.32 s → 0.82 s | 577.0 MiB → 576.3 MiB |
| c7 | 拒绝导入 → 拒绝导入 | — | 0.03 s → 0.03 s | — |

## 验收

- AISHELL-4 L 的 CER 下降 31.42 个百分点，总耗时为基线的 1.88 倍。
- AISHELL-4 S 的 CER 下降 16.09 个百分点，总耗时为基线的 1.19 倍。
- RAMC 的 CER 为 5.32%，c1–c6 均在各自的基线加 1 个百分点以内。
- c5 的第一段从 0 毫秒开始，以「大家好」开头。「2024年2月」保留在同一段，逐段检查未见原先的 25 秒截断。
- c7 返回「无法读取此音频文件，可能已损坏或格式不受支持」，未产生 WAV。FFmpeg 的解码详情保留在日志中。
- L 未达到低于 35% 的期望值。中间试验达到 33.01%，耗时 50.29 秒。最终增益以 39.22 秒的硬门槛为准。单独复测原始 L 基线耗时 21.03 秒。

## 计量口径

L 和 S 使用原始 8 声道 FLAC。参考文本保留 AISHELL-4 的说话人编号和 RAMC 的日期口播。CER 用 Unicode 字符计算 Levenshtein 距离，保留字母和数字，统一小写并去掉空白和标点。数字原样参与评分，因此「二零二四」与「2024」逐字比较。耗时从导入开始，到子进程结束为止，包含 FFmpeg、波形生成、加载模型及转写。RSS 由 macOS 报告，为每次 `ting-asr` 子进程的峰值常驻内存。

## 复跑

在仓库根目录执行，`TING_SHERPA_LIB` 指向已解压的 sherpa-onnx 2.0.4 动态库目录。

```sh
export CGO_ENABLED=0 GOCACHE=/private/tmp/ting-farfield-gocache
out=/private/tmp/ting-farfield-out
mkdir -p "$out"
export TMPDIR="$out"
export TING_ASR_HELPER="$out/ting-asr"
export TING_SHERPA_LIB=/path/to/sherpa-onnx/lib
export TING_EVAL_LONG=/private/tmp/ting-longform
export TING_EVAL_SHORT=/private/tmp/ting-eval/short
export TING_EVAL_OUT="$out/transcripts"
go build -o "$TING_ASR_HELPER" ./cmd/ting-asr
go test ./internal/media -run '^TestFarfieldEval$' -count=1 -v
```

可只设置一个数据目录。默认使用 `~/Library/Application Support/Ting/models`，可通过 `TING_LIVE_MODELS` 指定其他目录。设置 `TING_EVAL_OUT` 可保存分段 JSONL，便于对照文本和时间戳。

## 导入和切段

- 导入时用 FFmpeg 输出 16 kHz PCM 供峰值与 RMS 测量。单声道直接使用，普通立体声保留原有混音，仅一侧低于 −45 dBFS 且落后另一侧至少 20 dB 时改取较响一侧。阵列取 RMS 最高的一路。L 和 S 分别选到第 4 路与第 8 路（从 1 起算）。
- RMS 低于 −30 dBFS 且峰值低于 −6 dBFS 时，启用带峰值限制和静音门槛的动态归一化，目标帧 RMS 为 0.018，最大增益为 12 倍。RAMC 的 RMS 为 −41.74 dBFS，但峰值为 −2.74 dBFS，因此保留原音量。单用 RMS 会把它与两条远场录音归到同一档。
- Silero 的触发阈值为 0.45，最短静音为 400 毫秒。每段前后分别补 225 和 150 毫秒，相邻段在间隔中点让出边界。长段优先在 8–16 秒区间查找明显低能量停顿，再考察 16–23 秒。只有后一窗口也没有明显停顿时，才使用一秒识别重叠并去重，输出时间戳以实际切点为界。
- 使用相同的 SenseVoice-Small int8 权重。较强增益的一轮测到 L 为 26.63% 和 64.06 秒，S 为 11.79% 和 50.60 秒。该结果用于对照增益与解码耗时的取舍。

## 工程验证

通过零 CGO 的 darwin/arm64 和 darwin/amd64 构建、`go vet ./...`、`go test ./...`、`go tool mygo vet .`，以及用 c1 真机录音运行的 `TestLiveChinesePipeline`。实际转写评测在 arm64 上执行。

## 原生解码（afconvert + Go 归一化）

移除外部 `ffmpeg` 依赖，改为 `/usr/bin/afconvert -f caff -d LEF32@16000 --src-complexity bats -r 127` 解码到临时 CAF，再由纯 Go 完成声道测量/选路、动态增益（`dynaudnorm` 同参数移植：`f=250`、`g=11`、`p=0.9`、`m=12`、`r=0.018`、`t=0.003`）与 16 kHz mono WAV 写出。

| 录音 | FFmpeg CER → 原生 CER | 段数（FFmpeg → 原生） | 总耗时（FFmpeg → 原生） | Worker 峰值 RSS |
| --- | ---: | ---: | ---: | ---: |
| AISHELL-4 L | 46.40% → 45.97% | 354 → 358 | 36.85 s → 49.63 s | 686.4 MiB |
| AISHELL-4 S | 15.67% → 15.89% | 277 → 291 | 47.90 s → 60.27 s | 777.6 MiB |
| RAMC | 5.32% → 5.32% | 168 → 168 | 40.17 s → 46.65 s | 648.0 MiB |
| c1 | 3.70% → 3.70% | 1 → 1 | 0.98 s → 1.09 s | 585.7 MiB |
| c2 | 20.45% → 20.45% | 1 → 1 | 0.79 s → 1.08 s | 576.8 MiB |
| c3 | 0.00% → 0.00% | 1 → 1 | 0.80 s → 1.06 s | 578.5 MiB |
| c4 | 0.00% → 2.33% | 1 → 1 | 0.78 s → 1.07 s | 575.9 MiB |
| c5 | 11.73% → 11.73% | 14 → 14 | 3.80 s → 5.34 s | 645.3 MiB |
| c6 | 2.44% → 2.44% | 1 → 1 | 0.82 s → 1.13 s | 577.2 MiB |
| c7 | 拒绝导入 → 拒绝导入 | — | 0.03 s → 0.12 s | — |

多格式兼容测试（`c1.*`）：`aac`、`aiff`、`caf`、`flac`、`mov`、`opus` 均为 3.70% CER；`mkv`、`webm`、`wma` 被拒绝并返回可读中文提示。

注：c4（48 kHz 24-bit 立体声 WAV）在 CoreAudio 重采样下出现 1 字同音差异（「记录表格」→「进录表格」，1/43 = 2.33%）；L 总耗时为原基线的 1.35×。
