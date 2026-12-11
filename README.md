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

应用包自带 Go 转写子进程、sherpa-onnx 和 ONNX Runtime，无需安装 Python 或 uv。在应用内下载识别模型后即可离线转写。模型保存在 `~/Library/Application Support/Ting/models/`。

## 安装

1. 从 [Releases](../../releases) 下载 `ting-<版本>.dmg`，把「听录」拖进「应用程序」。
2. 安装 ffmpeg：`brew install ffmpeg`。
3. 首次打开前放行（见下）。
4. 打开听录，在「本地模型管理」里下载 SenseVoice-Small（约 230 MB），之后即可离线转写。

### 首次打开：放行未签名应用

目前版本**没有 Apple Developer ID 签名，也未经公证**，第一次打开时 macOS 会提示无法验证开发者并拦截。应用功能不受影响，放行一次即可：

1. 双击打开听录，系统弹出拦截提示后点「完成」。
2. 打开「系统设置 → 隐私与安全性」，滚到页面底部，在「已阻止使用“ting”」旁点「仍要打开」。
3. 输入登录密码确认，再点一次「仍要打开」。之后即可正常使用。

也可以在终端执行一条命令代替上面三步：

```sh
xattr -dr com.apple.quarantine /Applications/ting.app
```

macOS 15 起，Finder 里「右键 → 打开」已不能绕过这一提示。正式签名与公证会在后续版本补上。

## 开发

```sh
export CGO_ENABLED=0
sh scripts/build-asr.sh         # 首次开发运行，或修改 ASR helper 后
TING_FAKE=1 go tool mygo dev    # 样例数据
go tool mygo dev                # 真实数据
go test ./...
go vet ./...
go tool mygo vet .
go tool mygo build -platform darwin/universal
```

打包会自动构建并签入 universal helper 和两份动态库。脚本首次从 GitHub 下载固定版本的运行库并校验 SHA-256，也可通过 `TING_SHERPA_ARCHIVE` 传入本地原始压缩包，或通过 `TING_SHERPA_SOURCE_LIB` 传入已解压的 `lib/` 路径。

架构与数据模型见 [docs/PLAN.md](docs/PLAN.md)，Worker 协议见 [workers/README.md](workers/README.md)。
