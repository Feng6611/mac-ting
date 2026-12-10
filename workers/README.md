# 听录离线转写 Worker

在仓库根目录执行 `uv sync --project workers`，再检查运行环境：

```sh
uv run --project workers python workers/asr_worker.py check-env
```

Apple Silicon 使用原生 arm64 Python，Intel Mac 使用原生 x86_64 Python（Worker 报告为 `amd64`）。两者均通过 sherpa-onnx 在 CPU 上推理。首次安装依赖和下载模型需要联网。模型就绪后，音频和转写结果均在本机处理。

```sh
uv run --project workers python workers/asr_worker.py download \
  --model-id sensevoice-small-int8 --models-dir ./local-models --registry workers/models.json

uv run --project workers python workers/asr_worker.py transcribe \
  --audio recording.wav --model-id sensevoice-small-int8 \
  --models-dir ./local-models --registry workers/models.json
```

输入为 16 kHz 单声道 16-bit PCM WAV。标准输出为 UTF-8 JSONL，每识别完一段即输出对应时间戳和文本。

## 添加本地模型

在 `models.json` 的 `models` 数组中复制一条同类型配置，给模型设定唯一 `id`，将 `recognizer` 设为 `sense-voice` 或 `paraformer`。把文件放入 `--models-dir`，更新相对该目录的 `asrModelPath`、`tokensPath`、`vadModelPath`，并按需设置 `punctModelPath` 或 SenseVoice 的 `useItn`。可直接用新 ID 转写。

若需要自动下载，更新 `assets` 中的 `url`、`archive`（`none` 或 `tar.bz2`）和 `targetDir`，并将 `checkFiles` 写成相对 `targetDir` 的路径。使用 `--mirror` 可在原 URL 前加镜像前缀，或用镜像模板中的 `{url}` 插入完整原 URL。
