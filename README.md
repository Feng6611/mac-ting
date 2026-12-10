# 听录（Ting）

本地离线的中文调研录音转写与校对工具，macOS 原生界面（[MyGo](https://github.com/egoist/mygo)），语音识别跑在本机的 [sherpa-onnx](https://github.com/k2-fsa/sherpa-onnx) 上，录音和文字都不出电脑。支持 Apple Silicon 与 Intel Mac。

## 能做什么

- 拖入或批量导入常见音视频：m4a、mp3、wav、flac、aac、ogg、opus、amr、wma、mp4、mov、mkv、webm
- 离线转写：SenseVoice-Small（默认，自带标点与数字规整）、Paraformer-zh；Silero VAD 给长录音自然断句
- 音文联动校对：点句跳播、播放高亮、0.75×–2× 变速不变调、单句循环、行内修订（保留模型原稿）、星标与批注、撤销重做
- 同一录音可换模型重跑，多版本并存，不覆盖人工修订
- 全文检索；导出 Markdown、TXT、SRT、JSON，可整项目批量导出

## 运行前提

| 依赖 | 用途 | 安装 |
|---|---|---|
| `ffmpeg` | 把各种音视频解码成 16 kHz 单声道 WAV | `brew install ffmpeg` |
| `uv` | 首次运行时安装转写 Worker 的 Python 环境（sherpa-onnx） | `brew install uv` |

识别模型在应用内下载（SenseVoice-Small 约 230 MB），存放在 `~/Library/Application Support/Ting/`。首次装依赖和下载模型需要联网，之后全程离线。

## 安装

从 [Releases](../../releases) 下载 dmg，把「听录」拖进「应用程序」。0.1.0 为 ad-hoc 签名、未公证，首次打开需在 Finder 里右键 → 打开，或执行：

```sh
xattr -dr com.apple.quarantine /Applications/ting.app
```

## 开发

```sh
TING_FAKE=1 go tool mygo dev      # 样例数据
go tool mygo dev                  # 真实数据
CGO_ENABLED=0 go test ./...
python3 -m unittest discover -s workers/tests
go tool mygo build -platform darwin/universal
```

架构与数据模型见 [docs/PLAN.md](docs/PLAN.md)，Worker 协议见 [workers/README.md](workers/README.md)。
