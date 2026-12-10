#!/usr/bin/env python3
"""Local ASR and model installation for Ting's JSONL worker protocol."""

import argparse
from array import array
from contextlib import contextmanager
import fcntl
import json
import os
from pathlib import Path, PurePosixPath
import platform
import re
import shutil
import signal
import sys
import tarfile
import tempfile
import time
from urllib.parse import unquote, urlsplit
from urllib.request import Request, urlopen
import wave


SAMPLE_RATE = 16000
VAD_WINDOW = 512
MAX_SPEECH_SECONDS = 25
DOWNLOAD_INTERVAL = 0.25
CONTROL_TAG = re.compile(r"<\|[^<>]*\|>")
_event_stream = None


class WorkerError(Exception):
    def __init__(self, code, message, exit_code=1):
        super().__init__(message)
        self.code = code
        self.exit_code = exit_code


def emit(obj: dict):
    print(json.dumps(obj, ensure_ascii=False, separators=(",", ":")),
          file=_event_stream or sys.stdout, flush=True)


def normalize_arch(machine):
    machine = machine.lower()
    return {"x86_64": "amd64", "aarch64": "arm64"}.get(machine, machine)


def check_env(_args):
    sherpa = None
    try:
        import sherpa_onnx as sherpa
    except Exception as exc:
        print(f"sherpa-onnx: {exc}", file=sys.stderr)
    emit({
        "arch": normalize_arch(platform.machine()),
        "pythonPath": sys.executable,
        "sherpaAvailable": sherpa is not None,
        "sherpaVersion": str(getattr(sherpa, "__version__", "")),
    })


def load_model(registry, model_id):
    try:
        data = json.loads(registry.read_text(encoding="utf-8"))
        models = data["models"]
        if not isinstance(models, list):
            raise ValueError("models 必须是数组")
        for spec in models:
            if spec["id"] == model_id:
                return spec
    except (OSError, ValueError, KeyError, TypeError) as exc:
        raise WorkerError("invalid_registry", f"无法读取模型注册表：{exc}") from exc
    raise WorkerError("unknown_model", f"未知模型：{model_id}", 2)


def relative_path(name):
    path = PurePosixPath(name)
    if path.is_absolute() or ".." in path.parts:
        raise ValueError(f"不安全的路径：{name}")
    return path


def model_path(root, name):
    path = root / relative_path(name)
    if not path.resolve().is_relative_to(root.resolve()):
        raise ValueError(f"模型路径超出模型目录：{name}")
    return path


def nonempty_file(path):
    try:
        return path.is_file() and path.stat().st_size > 0
    except FileNotFoundError:
        return False


def asset_ready(directory, checks):
    return bool(checks) and all(nonempty_file(model_path(directory, name))
                                for name in checks)


def mirror_url(url, mirror):
    if not mirror:
        return url
    if "{url}" in mirror:
        return mirror.replace("{url}", url)
    return f"{mirror.rstrip('/')}/{url}"


def download_file(url, destination, filename):
    request = Request(url, headers={"User-Agent": "Ting-Worker/0.1"})
    downloaded = 0
    last_report = float("-inf")

    def report(percent):
        emit({
            "type": "progress", "file": filename, "downloaded": downloaded,
            "totalBytes": total, "percent": percent, "message": f"正在下载 {filename}",
        })

    with urlopen(request, timeout=30) as response, destination.open("wb") as output:
        length = response.headers.get("Content-Length", "")
        total = int(length) if length.isdecimal() else 0
        while chunk := response.read(256 * 1024):
            output.write(chunk)
            downloaded += len(chunk)
            now = time.monotonic()
            if now - last_report >= DOWNLOAD_INTERVAL and (not total or downloaded < total):
                report(downloaded * 100 // total if total else 0)
                last_report = now
    if not downloaded or (total and downloaded != total):
        raise ValueError(f"下载文件大小不完整：{filename}")
    remaining = DOWNLOAD_INTERVAL - (time.monotonic() - last_report)
    if remaining > 0:
        time.sleep(remaining)
    report(100)


def extract_tar_bz2(source, directory):
    with tarfile.open(source, "r:bz2") as archive:
        for member in archive:
            target = directory / relative_path(member.name)
            if member.isdir():
                target.mkdir(parents=True, exist_ok=True)
            elif member.isfile():
                target.parent.mkdir(parents=True, exist_ok=True)
                with archive.extractfile(member) as data, target.open("xb") as output:
                    shutil.copyfileobj(data, output)
            else:
                raise ValueError(f"压缩包含有不支持的条目：{member.name}")


def install_archive(part, staging_root, target, checks):
    with tempfile.TemporaryDirectory(dir=staging_root) as temporary:
        staging = Path(temporary)
        extracted = staging / "extracted"
        extracted.mkdir()
        extract_tar_bz2(part, extracted)
        wrapped = extracted / target.name
        if asset_ready(wrapped, checks):
            source = wrapped
        elif asset_ready(extracted, checks):
            source = extracted
        else:
            raise ValueError(f"压缩包缺少所需文件：{target.name}")

        target.parent.mkdir(parents=True, exist_ok=True)
        backup = staging / "previous"
        try:
            if target.exists() or target.is_symlink():
                target.rename(backup)
            source.replace(target)
        finally:
            if (backup.exists() or backup.is_symlink()) and not target.exists():
                backup.rename(target)


def download(args):
    spec = load_model(args.registry, args.model_id)
    staging_root = args.models_dir / ".downloads"
    staging_root.mkdir(parents=True, exist_ok=True)
    # One lock per model directory also covers assets shared by multiple models.
    with (staging_root / ".lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        for asset in spec["assets"]:
            asset_id = asset["id"]
            target = model_path(args.models_dir, asset["targetDir"])
            checks = asset["checkFiles"]
            if asset_ready(target, checks):
                emit({"type": "status", "stage": "already_installed",
                      "message": f"已安装 {asset_id}"})
                continue

            url = asset["url"]
            filename = PurePosixPath(unquote(urlsplit(url).path)).name
            if not filename or filename == ".." or Path(asset_id).name != asset_id or not asset_id:
                raise ValueError(f"无效的模型资源：{asset_id}")
            archive = asset["archive"]
            if archive not in {"none", "tar.bz2"}:
                raise ValueError(f"不支持的压缩格式：{archive}")

            part = staging_root / f"{asset_id}.part"
            try:
                emit({"type": "status", "stage": "downloading",
                      "message": f"正在下载 {asset_id}"})
                download_file(mirror_url(url, args.mirror), part, filename)
                if archive == "tar.bz2":
                    install_archive(part, staging_root, target, checks)
                else:
                    destination = model_path(target, filename)
                    # Validate the prospective installation before replacing its file.
                    if not checks or not all(
                        nonempty_file(part if relative_path(name) == PurePosixPath(filename)
                                      else model_path(target, name))
                        for name in checks
                    ):
                        raise ValueError(f"下载资源缺少所需文件：{asset_id}")
                    target.mkdir(parents=True, exist_ok=True)
                    part.replace(destination)
                if not asset_ready(target, checks):
                    raise ValueError(f"模型文件校验失败：{asset_id}")
            finally:
                part.unlink(missing_ok=True)
    emit({"type": "done", "message": "模型下载完成"})


@contextmanager
def open_pcm_wav(path):
    try:
        source = wave.open(os.fspath(path), "rb")
    except (OSError, EOFError, wave.Error) as exc:
        raise WorkerError("audio_invalid", f"无法打开 WAV：{path}（{exc}）") from exc
    with source:
        if (source.getframerate(), source.getnchannels(), source.getsampwidth(),
                source.getcomptype()) != (SAMPLE_RATE, 1, 2, "NONE"):
            raise WorkerError("audio_invalid", "音频必须为 16 kHz 单声道 16-bit PCM WAV")
        yield source


def read_samples(source, count):
    data = source.readframes(count)
    if len(data) != count * 2:
        raise WorkerError("audio_invalid", "WAV 音频数据不完整")
    # wave returns PCM in native byte order.
    return array("f", (sample / 32768.0 for sample in array("h", data)))


def onnx_path(models_dir, relative):
    path = model_path(models_dir, relative)
    if path.name == "model.int8.onnx" and not nonempty_file(path):
        fallback = model_path(models_dir, str(relative_path(relative).with_name("model.onnx")))
        if nonempty_file(fallback):
            return fallback
    return path


def create_recognizer(sherpa, spec, paths, threads):
    kwargs = {"tokens": str(paths["tokensPath"]), "num_threads": threads, "provider": "cpu"}
    model = str(paths["asrModelPath"])
    if spec["recognizer"] == "sense-voice":
        return sherpa.OfflineRecognizer.from_sense_voice(
            model=model, use_itn=bool(spec.get("useItn", True)), language="auto", **kwargs)
    if spec["recognizer"] == "paraformer":
        return sherpa.OfflineRecognizer.from_paraformer(paraformer=model, **kwargs)
    raise WorkerError("unsupported_recognizer", f"不支持的识别器：{spec['recognizer']}")


def create_punctuation(sherpa, path, threads):
    model = sherpa.OfflinePunctuationModelConfig(
        ct_transformer=str(path), num_threads=max(1, min(2, threads)), provider="cpu")
    return sherpa.OfflinePunctuation(sherpa.OfflinePunctuationConfig(model=model))


def create_vad(sherpa, path):
    config = sherpa.VadModelConfig()
    # Set fields on the config for older bindings with a different constructor.
    config.silero_vad.model = str(path)
    config.silero_vad.threshold = 0.5
    config.silero_vad.min_silence_duration = 0.45
    config.silero_vad.min_speech_duration = 0.25
    if hasattr(config.silero_vad, "max_speech_duration"):
        config.silero_vad.max_speech_duration = float(MAX_SPEECH_SECONDS)
    config.silero_vad.window_size = VAD_WINDOW
    return sherpa.VoiceActivityDetector(config, buffer_size_in_seconds=120)


def speech_segments(source, vad):
    frame_count = source.getnframes()
    short_clip = array("f") if frame_count <= 30 * SAMPLE_RATE else None
    segments = []

    def drain_vad():
        while not vad.empty():
            segment = vad.front
            start = segment.start
            # Trim any padding added to the final incomplete VAD window.
            samples = array("f", segment.samples)
            del samples[max(0, frame_count - start):]
            vad.pop()
            # Silero's max duration raises its threshold. Cap inference size
            # even when continuous speech stays above that threshold.
            limit = MAX_SPEECH_SECONDS * SAMPLE_RATE
            if len(samples) > limit:
                for offset in range(0, len(samples), limit):
                    segments.append((start + offset, samples[offset:offset + limit]))
            elif samples:
                segments.append((start, samples))

    for start in range(0, frame_count, VAD_WINDOW):
        samples = read_samples(source, min(VAD_WINDOW, frame_count - start))
        if short_clip is not None:
            short_clip.extend(samples)
        samples.extend([0.0] * (VAD_WINDOW - len(samples)))
        vad.accept_waveform(samples)
        drain_vad()
    vad.flush()
    drain_vad()
    if not segments and short_clip is not None and any(short_clip):
        segments.append((0, short_clip))
    return segments


def clean_text(text):
    return CONTROL_TAG.sub("", text).strip()


def transcribe(args):
    started = time.monotonic()
    spec = load_model(args.registry, args.model_id)
    paths = {key: onnx_path(args.models_dir, spec[key])
             for key in ("asrModelPath", "tokensPath", "vadModelPath")}
    for path in paths.values():
        if not nonempty_file(path):
            raise WorkerError("model_missing", f"缺少模型文件：{path}", 3)

    with open_pcm_wav(args.audio) as source:
        emit({"type": "status", "stage": "loading_model", "message": "正在加载模型..."})
        try:
            import sherpa_onnx as sherpa
        except (ImportError, OSError) as exc:
            raise WorkerError("sherpa_unavailable", f"无法加载 sherpa-onnx：{exc}") from exc

        threads = args.threads or max(1, min(4, os.cpu_count() or 2))
        recognizer = create_recognizer(sherpa, spec, paths, threads)
        punctuation = None
        if relative := spec.get("punctModelPath"):
            path = onnx_path(args.models_dir, relative)
            if nonempty_file(path):
                punctuation = create_punctuation(sherpa, path, threads)

        vad = create_vad(sherpa, paths["vadModelPath"])
        segments = speech_segments(source, vad)

    seq = 0
    total = len(segments)
    for index, (start, samples) in enumerate(segments, 1):
        stream = recognizer.create_stream()
        stream.accept_waveform(SAMPLE_RATE, samples)
        recognizer.decode_stream(stream)
        text = clean_text(stream.result.text)
        if text and punctuation is not None:
            text = clean_text(punctuation.add_punctuation(text))
        if text:
            seq += 1
            emit({
                "type": "segment", "seq": seq, "startMs": start * 1000 // SAMPLE_RATE,
                "endMs": (start + len(samples)) * 1000 // SAMPLE_RATE, "text": text,
            })
        emit({"type": "progress", "done": index, "total": total, "percent": index * 100 // total,
              "message": f"正在转写 {index}/{total} 段"})
    emit({"type": "done", "elapsedMs": int((time.monotonic() - started) * 1000),
          "segmentCount": seq})


def positive_threads(value):
    threads = int(value)
    if threads < 1:
        raise argparse.ArgumentTypeError("线程数必须大于 0")
    return threads


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("check-env").set_defaults(run=check_env)
    for name, run in (("download", download), ("transcribe", transcribe)):
        command = commands.add_parser(name)
        command.set_defaults(run=run)
        command.add_argument("--model-id", required=True)
        command.add_argument("--models-dir", type=Path, required=True)
        command.add_argument("--registry", type=Path, required=True)
        if name == "download":
            command.add_argument("--mirror", default="")
        else:
            command.add_argument("--audio", type=Path, required=True)
            command.add_argument("--threads", type=positive_threads)

    args = parser.parse_args(argv)
    try:
        args.run(args)
    except WorkerError as exc:
        emit({"type": "error", "code": exc.code, "message": str(exc)})
        return exc.exit_code
    except KeyboardInterrupt:
        return 130
    except Exception as exc:
        emit({"type": "error", "code": f"{args.command}_failed", "message": str(exc)})
        return 1
    return 0


def exit_on_signal(signum, _frame):
    raise SystemExit(128 + signum)


if __name__ == "__main__":
    # Native termination works even when inference is inside an ONNX call.
    # During downloads let Python unwind first so the partial file is removed.
    for signum in (signal.SIGINT, signal.SIGTERM):
        handler = signal.SIG_DFL if sys.argv[1:2] == ["transcribe"] else exit_on_signal
        signal.signal(signum, handler)

    # Preserve stdout for the protocol, including when C++ writes diagnostics to fd 1.
    with os.fdopen(os.dup(sys.stdout.fileno()), "w", encoding="utf-8") as _event_stream:
        os.dup2(sys.stderr.fileno(), sys.stdout.fileno())
        raise SystemExit(main())
