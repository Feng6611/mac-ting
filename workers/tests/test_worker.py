import contextlib
import io
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
import tarfile
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch
import wave


WORKERS = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(WORKERS))
import asr_worker as worker


def write_tar(path, files):
    with tarfile.open(path, "w:bz2") as archive:
        for name, data in files.items():
            member = tarfile.TarInfo(name)
            member.size = len(data)
            archive.addfile(member, io.BytesIO(data))


def write_wav(path, samples, channels=1, rate=16000):
    with wave.open(str(path), "wb") as output:
        output.setparams((channels, 2, rate, 0, "NONE", "not compressed"))
        output.writeframes(struct.pack(f"<{len(samples)}h", *samples))


class FakeVAD:
    def __init__(self, first=None, tail=None):
        self.windows = []
        self.queue = []
        self.first = first
        self.tail = tail
        self.flushed = False

    def accept_waveform(self, samples):
        self.windows.append(list(samples))
        if self.first is not None:
            self.queue.append(self.first)
            self.first = None

    def empty(self):
        return not self.queue

    @property
    def front(self):
        return self.queue[0]

    def pop(self):
        self.queue.pop(0)

    def flush(self):
        self.flushed = True
        if self.tail is not None:
            self.queue.append(self.tail)


class WorkerTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.models = self.root / "models"
        self.registry = self.root / "models.json"

    def command(self, command, *extra, model_id="custom"):
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            code = worker.main([
                command, "--model-id", model_id, "--models-dir", str(self.models),
                "--registry", str(self.registry), *extra,
            ])
        return code, [json.loads(line) for line in output.getvalue().splitlines()]

    def set_registry(self, spec):
        self.registry.write_text(json.dumps({"version": 1, "models": [
            {"id": "custom", **spec},
        ]}), encoding="utf-8")

    def test_check_env(self):
        for machine, arch in (("x86_64", "amd64"), ("arm64", "arm64"), ("aarch64", "arm64")):
            for version in (None, "1.12.0"):
                module = None if version is None else SimpleNamespace(__version__=version)
                output = io.StringIO()
                with self.subTest(machine=machine, version=version), (
                    patch.object(worker.platform, "machine", return_value=machine)
                ), patch.dict(sys.modules, sherpa_onnx=module), (
                    contextlib.redirect_stdout(output)
                ), contextlib.redirect_stderr(io.StringIO()):
                    self.assertEqual(worker.main(["check-env"]), 0)
                    self.assertEqual(json.loads(output.getvalue()), {
                        "arch": arch, "pythonPath": sys.executable,
                        "sherpaAvailable": version is not None, "sherpaVersion": version or "",
                    })

    def test_check_env_routes_native_diagnostics_to_stderr(self):
        self.root.joinpath("sherpa_onnx.py").write_text(
            "import os\nos.write(1, b'native diagnostic\\n')\n__version__ = 'test'\n",
            encoding="utf-8",
        )
        result = subprocess.run(
            [sys.executable, str(WORKERS / "asr_worker.py"), "check-env"],
            env={**os.environ, "PYTHONPATH": str(self.root)},
            capture_output=True, text=True, timeout=5, check=True,
        )
        self.assertEqual(result.stderr, "native diagnostic\n")
        self.assertEqual(json.loads(result.stdout)["sherpaVersion"], "test")
        self.assertTrue(result.stdout.endswith("\n"))

    def test_registry_and_asset_checks(self):
        registry = WORKERS / "models.json"
        data = json.loads(registry.read_text(encoding="utf-8"))
        self.assertEqual(data["version"], 1)
        for spec in data["models"]:
            with self.subTest(model=spec["id"]):
                self.assertEqual(worker.load_model(registry, spec["id"]), spec)
                self.assertIn(spec["recognizer"], {"sense-voice", "paraformer"})
                self.assertTrue(spec["intelReady"])
                self.assertTrue(spec["assets"])
                for asset in spec["assets"]:
                    self.assertIn(asset["archive"], {"none", "tar.bz2"})
                    self.assertTrue(asset["checkFiles"])

        checks = ["model.onnx", "nested/tokens.txt"]
        self.assertFalse(worker.asset_ready(self.root, checks))
        (self.root / checks[0]).write_bytes(b"")
        (self.root / "nested").mkdir()
        (self.root / checks[1]).write_bytes(b"tokens")
        self.assertFalse(worker.asset_ready(self.root, checks))
        (self.root / checks[0]).write_bytes(b"model")
        self.assertTrue(worker.asset_ready(self.root, checks))
        self.assertFalse(worker.asset_ready(self.root, ["."]))

    def test_unknown_model_and_invalid_registry(self):
        self.set_registry({})
        for command, extra in (("download", []), ("transcribe", ["--audio", "missing.wav"])):
            code, events = self.command(command, *extra, model_id="unknown")
            self.assertEqual(code, 2)
            self.assertEqual(events, [
                {"type": "error", "code": "unknown_model", "message": "未知模型：unknown"},
            ])
        self.registry.write_text("{}", encoding="utf-8")
        code, events = self.command("download")
        self.assertEqual(code, 1)
        self.assertEqual(events[0]["code"], "invalid_registry")

    def test_mirror_url(self):
        url = "https://origin.example/model.onnx?version=1"
        for mirror, expected in (
            ("", url),
            ("https://mirror.example///", f"https://mirror.example/{url}"),
            ("https://mirror.example/fetch/{url}", f"https://mirror.example/fetch/{url}"),
        ):
            with self.subTest(mirror=mirror):
                self.assertEqual(worker.mirror_url(url, mirror), expected)

    def test_install_flat_and_wrapped_archives_over_incomplete_model(self):
        source = self.root / "asset.part"
        target = self.root / "model"
        target.mkdir()
        (target / "model.onnx").touch()
        checks = ["model.onnx", "tokens.txt"]
        for prefix in ("", "model/"):
            with self.subTest(prefix=prefix):
                write_tar(source, {prefix + name: name.encode() for name in checks})
                worker.install_archive(source, self.root, target, checks)
                self.assertTrue(worker.asset_ready(target, checks))
                self.assertEqual((target / checks[0]).read_bytes(), checks[0].encode())

    def test_archive_rejects_traversal_absolute_paths_and_links(self):
        source = self.root / "asset.part"
        target = self.root / "staging"
        target.mkdir()
        outside = self.root / "evil"
        for name in ("../evil", f"{outside}", "sub/../../evil"):
            with self.subTest(name=name):
                write_tar(source, {name: b"unexpected"})
                with self.assertRaisesRegex(ValueError, "不安全的路径"):
                    worker.extract_tar_bz2(source, target)
        for kind in (tarfile.SYMTYPE, tarfile.LNKTYPE, tarfile.FIFOTYPE):
            with self.subTest(kind=kind):
                with tarfile.open(source, "w:bz2") as archive:
                    entry = tarfile.TarInfo("link")
                    entry.type = kind
                    entry.linkname = str(outside)
                    archive.addfile(entry)
                with self.assertRaisesRegex(ValueError, "不支持的条目"):
                    worker.extract_tar_bz2(source, target)
        self.assertFalse(outside.exists())
        self.assertEqual(list(target.iterdir()), [])

    def test_download_installs_and_skips_existing_assets(self):
        self.set_registry({"assets": [
            {"id": "vad", "url": "https://origin.example/vad.onnx?version=1",
             "archive": "none", "targetDir": "vad", "checkFiles": ["vad.onnx"]},
            {"id": "asr", "url": "https://origin.example/asr.tar.bz2",
             "archive": "tar.bz2", "targetDir": "asr", "checkFiles": ["model.onnx"]},
        ]})
        source = self.root / "asr.tar.bz2"
        write_tar(source, {"asr/model.onnx": b"model"})

        def response(data):
            content = io.BytesIO(data)
            content.headers = {"Content-Length": str(len(data))}
            return content

        with patch.object(worker, "urlopen", side_effect=[
            response(b"vad"), response(source.read_bytes()),
        ]) as fetch:
            code, events = self.command("download", "--mirror", "https://mirror.example/")
            retry_code, retry_events = self.command("download")
        self.assertEqual((code, retry_code), (0, 0))
        self.assertEqual(fetch.call_count, 2)
        self.assertEqual(fetch.call_args_list[0].args[0].full_url,
                         "https://mirror.example/https://origin.example/vad.onnx?version=1")
        self.assertEqual(fetch.call_args_list[0].kwargs["timeout"], 30)
        self.assertEqual([event["type"] for event in events],
                         ["status", "progress", "status", "progress", "done"])
        self.assertEqual(events[1], {
            "type": "progress", "file": "vad.onnx", "downloaded": 3, "totalBytes": 3,
            "percent": 100, "message": "正在下载 vad.onnx",
        })
        self.assertEqual([event.get("stage") for event in retry_events],
                         ["already_installed", "already_installed", None])
        self.assertEqual(retry_events[-1], {"type": "done", "message": "模型下载完成"})
        self.assertEqual((self.models / "vad/vad.onnx").read_bytes(), b"vad")
        self.assertEqual((self.models / "asr/model.onnx").read_bytes(), b"model")
        self.assertEqual(list((self.models / ".downloads").glob("*.part")), [])

    def test_invalid_archive_preserves_existing_files_and_cleans_download(self):
        self.set_registry({"assets": [
            {"id": "asr", "url": "https://origin.example/asr.tar.bz2",
             "archive": "tar.bz2", "targetDir": "asr",
             "checkFiles": ["model.onnx", "tokens.txt"]},
        ]})
        (self.models / "asr").mkdir(parents=True)
        existing = self.models / "asr/model.onnx"
        existing.write_bytes(b"old")
        source = self.root / "asr.tar.bz2"
        write_tar(source, {"model.onnx": b"new"})
        content = io.BytesIO(source.read_bytes())
        content.headers = {}
        with patch.object(worker, "urlopen", return_value=content):
            code, events = self.command("download")
        self.assertEqual(code, 1)
        self.assertEqual(events[-1]["code"], "download_failed")
        self.assertEqual(existing.read_bytes(), b"old")
        self.assertEqual(list((self.models / ".downloads").glob("*.part")), [])

    def test_wav_reader(self):
        path = self.root / "audio.wav"
        samples = [-32768, -16384, 0, 16384, 32767]
        write_wav(path, samples)
        with worker.open_pcm_wav(path) as source:
            output = worker.read_samples(source, len(samples))
        self.assertEqual(output.typecode, "f")
        self.assertEqual(list(output), [-1.0, -0.5, 0.0, 0.5, 32767 / 32768])

        for channels, rate in ((2, 16000), (1, 44100)):
            with self.subTest(channels=channels, rate=rate):
                write_wav(path, samples, channels=channels, rate=rate)
                with self.assertRaisesRegex(worker.WorkerError, "16 kHz 单声道"):
                    with worker.open_pcm_wav(path):
                        self.fail("accepted invalid WAV")

    def test_clean_sensevoice_tags(self):
        self.assertEqual(worker.clean_text(
            " <|zh|><|NEUTRAL|><|Speech|><|withitn|>你好世界。\n"), "你好世界。")

    def test_vad_fallback_for_short_non_silent_clip_only(self):
        path = self.root / "short.wav"
        for value in (0, 8):
            with self.subTest(value=value):
                vad = FakeVAD()
                write_wav(path, [value] * 600)
                with worker.open_pcm_wav(path) as audio:
                    segments = worker.speech_segments(audio, vad)
                self.assertEqual(len(vad.windows), 2)
                self.assertEqual([len(window) for window in vad.windows], [512, 512])
                self.assertTrue(vad.flushed)
                if value:
                    self.assertEqual(len(segments), 1)
                    start, samples = segments[0]
                    self.assertEqual(start, 0)
                    self.assertEqual(list(samples), [value / 32768] * 600)
                else:
                    self.assertEqual(segments, [])

    def test_long_vad_segment_is_split_and_padding_is_removed(self):
        path = self.root / "long.wav"
        limit = worker.MAX_SPEECH_SECONDS * worker.SAMPLE_RATE
        write_wav(path, [200] * (limit + 1))
        vad = Mock()
        vad.empty.side_effect = [True] * ((limit // 512) + 1) + [False, True]
        vad.front = SimpleNamespace(start=0, samples=[0.25] * (limit + 512))
        with worker.open_pcm_wav(path) as source:
            segments = worker.speech_segments(source, vad)
        self.assertEqual([(start, len(samples)) for start, samples in segments],
                         [(0, limit), (limit, 1)])
        vad.pop.assert_called_once()

    def test_transcribe_streams_exact_events(self):
        self.set_registry({
            "recognizer": "sense-voice", "asrModelPath": "asr/model.int8.onnx",
            "tokensPath": "asr/tokens.txt", "vadModelPath": "vad.onnx",
            "punctModelPath": "punct.onnx", "useItn": False,
        })
        (self.models / "asr").mkdir(parents=True)
        for relative in ("asr/model.onnx", "asr/tokens.txt", "vad.onnx", "punct.onnx"):
            (self.models / relative).write_bytes(b"test")
        audio = self.root / "audio.wav"
        write_wav(audio, [200] * 1024)
        vad = FakeVAD(
            first=SimpleNamespace(start=0, samples=[0.5] * 512),
            tail=SimpleNamespace(start=512, samples=[0.5] * 512),
        )
        sherpa = Mock()
        sherpa.VadModelConfig.return_value = SimpleNamespace(
            silero_vad=SimpleNamespace(max_speech_duration=0.0))
        sherpa.VoiceActivityDetector.return_value = vad
        recognizer = sherpa.OfflineRecognizer.from_sense_voice.return_value
        recognizer.create_stream.side_effect = [Mock(), Mock()]
        punctuate = sherpa.OfflinePunctuation.return_value.add_punctuation
        punctuate.return_value = "你好世界。"

        def decode(stream):
            emitted = [json.loads(line) for line in sys.stdout.getvalue().splitlines()]
            if len(emitted) == 1:
                stream.result.text = "<|zh|> 你好世界"
            else:
                self.assertEqual([event["type"] for event in emitted],
                                 ["status", "segment", "progress"])
                stream.result.text = "<|nospeech|> "

        recognizer.decode_stream.side_effect = decode
        with patch.dict(sys.modules, sherpa_onnx=sherpa), (
            patch.object(worker.time, "monotonic", side_effect=[1.0, 1.125])
        ):
            code, events = self.command("transcribe", "--audio", str(audio), "--threads", "3")
        self.assertEqual(code, 0)
        self.assertEqual(events, [
            {"type": "status", "stage": "loading_model", "message": "正在加载模型..."},
            {"type": "segment", "seq": 1, "startMs": 0, "endMs": 32, "text": "你好世界。"},
            {"type": "progress", "done": 1, "total": 2, "percent": 50, "message": "正在转写 1/2 段"},
            {"type": "progress", "done": 2, "total": 2, "percent": 100, "message": "正在转写 2/2 段"},
            {"type": "done", "elapsedMs": 125, "segmentCount": 1},
        ])
        punctuate.assert_called_once_with("你好世界")
        sherpa.OfflineRecognizer.from_sense_voice.assert_called_once_with(
            model=str(self.models / "asr/model.onnx"), tokens=str(self.models / "asr/tokens.txt"),
            use_itn=False, language="auto", provider="cpu", num_threads=3,
        )
        sherpa.OfflinePunctuationModelConfig.assert_called_once_with(
            ct_transformer=str(self.models / "punct.onnx"), num_threads=2, provider="cpu")
        config = sherpa.VadModelConfig.return_value
        self.assertEqual(vars(config.silero_vad), {
            "model": str(self.models / "vad.onnx"), "threshold": 0.5,
            "min_silence_duration": 0.45, "min_speech_duration": 0.25,
            "max_speech_duration": 25.0, "window_size": 512,
        })
        sherpa.VoiceActivityDetector.assert_called_once_with(config, buffer_size_in_seconds=120)

    def test_paraformer_parameters(self):
        sherpa = Mock()
        worker.create_recognizer(sherpa, {"recognizer": "paraformer"}, {
            "asrModelPath": Path("model.onnx"), "tokensPath": Path("tokens.txt"),
        }, 2)
        sherpa.OfflineRecognizer.from_paraformer.assert_called_once_with(
            paraformer="model.onnx", tokens="tokens.txt", num_threads=2, provider="cpu")

    def test_transcribe_missing_model(self):
        self.set_registry({
            "asrModelPath": "model.onnx", "tokensPath": "tokens.txt", "vadModelPath": "vad.onnx",
        })
        audio = self.root / "audio.wav"
        write_wav(audio, [0])
        code, events = self.command("transcribe", "--audio", str(audio))
        self.assertEqual(code, 3)
        self.assertEqual(len(events), 1)
        self.assertEqual(events[0]["code"], "model_missing")


if __name__ == "__main__":
    unittest.main()
