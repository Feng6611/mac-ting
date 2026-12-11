# 听录离线转写 Worker

从仓库根目录构建并执行独立的 Go 子进程。应用打包时会自动构建它并拷贝运行库。

```sh
CGO_ENABLED=0 sh scripts/build-asr.sh
helper=resources/darwin/ting-asr/ting-asr
"$helper" check-env

"$helper" download \
  --model-id sensevoice-small-int8 --models-dir ./local-models --registry workers/models.json

"$helper" transcribe \
  --audio recording.wav --model-id sensevoice-small-int8 \
  --models-dir ./local-models --registry workers/models.json
```

Apple Silicon 与 Intel Mac 均用 sherpa-onnx 在 CPU 上推理。输入为 16 kHz 单声道 16-bit PCM WAV。标准输出为 UTF-8 JSONL，诊断信息写入 stderr。模型下载完成后，音频和转写结果均在本机处理。

开发时可通过 `TING_ASR_HELPER` 指向单独编译的 helper，并通过 `TING_SHERPA_LIB` 指向两份 v2.0.4 动态库所在的目录。默认从 helper 所在目录加载动态库。

## 添加本地模型

在 `models.json` 的 `models` 数组中复制一条同类型配置，给模型设定唯一 `id`，将 `recognizer` 设为 `sense-voice` 或 `paraformer`。把文件放入 `--models-dir`，更新相对该目录的 `asrModelPath`、`tokensPath`、`vadModelPath`，并按需设置 `punctModelPath` 或 SenseVoice 的 `useItn`。可直接用新 ID 转写。

若需要自动下载，更新 `assets` 中的 `url`、`archive`（`none` 或 `tar.bz2`）和 `targetDir`，并将 `checkFiles` 写成相对 `targetDir` 的路径。使用 `--mirror` 可在原 URL 前加镜像前缀，或用镜像模板中的 `{url}` 插入完整原 URL。
