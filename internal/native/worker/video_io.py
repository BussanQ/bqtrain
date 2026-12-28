"""Bounded codec operations on files staged by Go. Never accept media URLs."""

from contextlib import contextmanager
from fractions import Fraction
from pathlib import Path

import av
import numpy as np
from PIL import Image, ImageOps

FORMATS = {
    ".mp4": "mov",
    ".webm": "matroska",
    ".avi": "avi",
    ".wav": "wav",
    ".mp3": "mp3",
    ".ogg": "ogg",
    ".flac": "flac",
    ".aac": "aac",
}
MAX_FRAME = 4096 * 2304
MAX_OUTPUT = 512 * 1024 * 1024


@contextmanager
def opened(path):
    file = Path(path)
    with (
        file.open("rb") as src,
        av.open(
            src, format=FORMATS[file.suffix], options={"protocol_whitelist": "pipe", "enable_drefs": "0"}
        ) as source,
    ):
        yield source


def as_image(value):
    if isinstance(value, Image.Image):
        return value.convert("RGB")
    if hasattr(value, "detach"):
        value = value.detach().float().cpu().numpy()
    array = np.asarray(value)
    if array.ndim == 3 and array.shape[-1] not in (1, 3, 4) and array.shape[0] in (1, 3, 4):
        array = np.moveaxis(array, 0, -1)
    if array.dtype.kind == "f":
        array = (array.clip(0, 1) * 255).round()
    return Image.fromarray(array.astype(np.uint8)).convert("RGB")


def as_audio(value):
    if hasattr(value, "detach"):
        value = value.detach().float().cpu().numpy()
    data = np.asarray(value, dtype=np.float32)
    if data.ndim == 3 and data.shape[0] == 1:
        data = data[0]
    if data.ndim == 1:
        data = data[None, :]
    if data.ndim == 2 and data.shape[0] > 2 and data.shape[1] in (1, 2):
        data = data.T
    if data.ndim != 2 or data.shape[0] not in (1, 2) or data.shape[1] < 1 or not np.isfinite(data).all():
        raise ValueError("模型返回了无效的音轨")
    return np.ascontiguousarray(data.clip(-1, 1))


def audio_frames(value, rate):
    layout = "stereo" if len(value) == 2 else "mono"
    for start in range(0, value.shape[-1], 1024):
        chunk = np.ascontiguousarray(value[:, start : start + 1024])
        frame = av.AudioFrame.from_ndarray(chunk, format="fltp", layout=layout)
        frame.sample_rate = rate
        frame.pts = start
        frame.time_base = Fraction(1, rate)
        yield frame


def write_video(path, frames, fps, audio=None, rate=None, *, webm=False):
    if not 1 <= fps <= 120:
        raise ValueError("视频帧率应在 1–120 之间")
    with av.open(str(path), "w", format="webm" if webm else "mp4") as container:
        video = container.add_stream("libvpx-vp9" if webm else "libx264", rate=fps)
        video.pix_fmt = "yuv420p"
        video.thread_count = 4
        if webm:
            video.options = {"deadline": "good", "cpu-used": "4", "crf": "32"}
        track = None
        if audio is not None:
            rate = int(rate or 0)
            if rate not in {8000, 12000, 16000, 22050, 24000, 32000, 44100, 48000, 64000, 88200, 96000}:
                raise ValueError("音频采样率无效")
            audio = as_audio(audio)
            track = container.add_stream("libopus" if webm else "aac", rate=rate)
            track.layout = "stereo" if len(audio) == 2 else "mono"
            track.bit_rate = 128000
        size = 0

        def mux(packets):
            nonlocal size
            for packet in packets:
                size += packet.size
                if size > MAX_OUTPUT:
                    raise ValueError("编码后的视频过大")
                container.mux(packet)

        count = 0
        for i, value in enumerate(frames):
            frame = as_image(value)
            if i == 0:
                video.width, video.height = frame.size
            if frame.size != (video.width, video.height):
                raise ValueError("视频帧尺寸不一致")
            out = av.VideoFrame.from_image(frame)
            out.pts = i
            out.time_base = Fraction(1, fps)
            mux(video.encode(out))
            count += 1
        if not count:
            raise ValueError("视频不包含任何画面")
        mux(video.encode())
        if track:
            n = round(count * rate / fps)
            for frame in audio_frames(audio[:, :n], rate):
                mux(track.encode(frame))
            mux(track.encode())


def probe(path):
    with opened(path) as container:
        if not container.streams.video:
            raise ValueError("没有视频轨道")
        track = container.streams.video[0]
        fps = float(track.average_rate or track.guessed_rate or 0)
        duration = (
            float(track.duration * track.time_base)
            if track.duration
            else float(container.duration or 0) / av.time_base
        )
        if not (
            track.width > 0
            and track.height > 0
            and track.width * track.height <= MAX_FRAME
            and 0 < fps <= 240
            and 0 < duration <= 86400
        ):
            raise ValueError("视频参数超出范围")
        return dict(
            width=track.width,
            height=track.height,
            num_frames=int(track.frames or round(duration * fps)),
            duration_s=duration,
            fps=fps,
            has_audio=bool(container.streams.audio),
        )


def read_audio(path, rate, start, end, *, mono=False):
    with opened(path) as source:
        if not source.streams.audio:
            return None
        if not 0 <= start < end <= 86400 or end - start > 600:
            raise ValueError("请选择不超过十分钟的音频")
        stream = source.streams.audio[0]
        if not 1 <= stream.channels <= 8 or not 4000 <= stream.rate <= 384000:
            raise ValueError("音频参数超出范围")
        resample = av.AudioResampler(format="fltp", layout="mono" if mono else "stereo", rate=rate)
        if start >= 2:
            source.seek(int((start - 1) * av.time_base), backward=True)
        chunks = []
        begin, finish = round(start * rate), round(end * rate)
        pos = 0
        samples = 0
        for frame in source.decode(audio=0):
            if frame.time is not None:
                pos = round((frame.time - float((stream.start_time or 0) * stream.time_base)) * rate)
            if pos >= finish:
                break
            for item in resample.resample(frame):
                lo, hi = max(0, begin - pos), min(item.samples, finish - pos)
                if hi > lo:
                    chunks.append(item.to_ndarray()[:, lo:hi])
                    samples += hi - lo
                pos += item.samples
            if samples > finish - begin + rate:
                raise ValueError("音频时间戳无效")
        for item in resample.resample(None):
            if pos < finish and pos + item.samples > begin:
                chunks.append(item.to_ndarray()[:, max(0, begin - pos) : finish - pos])
            pos += item.samples
        return np.ascontiguousarray(np.concatenate(chunks, axis=1)[:, : finish - begin]) if chunks else None


def iter_frames(path, *, start=0, end=15, fps=None, fit=None, limit=4000):
    with opened(path) as source:
        stream = source.streams.video[0]
        stream.thread_count = 4
        if start >= 2:
            source.seek(int((start - 1) * av.time_base), backward=True)
        original = float(stream.average_rate or stream.guessed_rate or 24)
        offset = float((stream.start_time or 0) * stream.time_base)
        i = 0
        prev = -1
        for index, frame in enumerate(source.decode(video=0)):
            if index > limit or frame.width * frame.height > MAX_FRAME:
                raise ValueError("截取的画面过多或尺寸过大")
            t = frame.time - offset if frame.time is not None else index / original
            if t >= end - 1e-6:
                break
            if t + 1e-6 < start:
                continue
            if fps and start + i / fps > t + 0.5 / original + 1e-6:
                continue
            if t < prev - 0.1:
                raise ValueError("视频时间戳无效")
            prev = t
            image = frame.to_image()
            if fit:
                image = ImageOps.fit(image, fit, method=Image.Resampling.LANCZOS)
            yield image
            i += 1
            while fps and start + i / fps < min(end, t + 1 / original) - 1e-6:
                yield image
                i += 1


def continuation(c):
    from collections import deque

    path = c["continuation_video"]
    meta = probe(path)
    if meta["duration_s"] > 15.001:
        raise ValueError("续写视频长度不能超过 15 秒")
    frames = deque(maxlen=5)
    for frame in iter_frames(path, fit=(c["width"], c["height"]), fps=int(c.get("fps") or 24)):
        frames.append(frame)
        if len(frames) == 5 and c.get("continuation_keep") == "first":
            break
    if len(frames) < 5:
        raise ValueError("续写视频按目标帧率采样后需有至少五帧")
    return list(frames)


def h3_references(c, images, rate):
    import torch
    from diffusers.modular_pipelines.minimax_h3.references import (
        MiniMaxH3ImageReference,
        MiniMaxH3VideoReference,
        MiniMaxH3AudioReference,
    )

    refs = [MiniMaxH3ImageReference(image=image) for image in images]
    budget = 128_000_000
    for item in c.get("reference_videos", []):
        path = item["video"]
        meta = probe(path)
        start = float(item.get("start", 0))
        end = min(float(item.get("end") or meta["duration_s"]), meta["duration_s"])
        if not 0 <= start < end or end - start > 15.001:
            raise ValueError("每段参考视频应在 15 秒内，可设置截取起止时间")
        ratio = min(1, (768 * 432 / (meta["width"] * meta["height"])) ** 0.5)
        fit = (max(2, round(meta["width"] * ratio)), max(2, round(meta["height"] * ratio)))
        frames = []
        for image in iter_frames(path, start=start, end=end, fps=24, fit=fit):
            budget -= image.width * image.height
            if budget < 0:
                raise ValueError("视频参考画面总量过大，请缩短素材")
            frames.append(image)
        if not frames:
            raise ValueError("参考视频片段中没有画面")
        audio = (
            read_audio(item["audio"], rate, 0, end - start)
            if item.get("audio")
            else read_audio(path, rate, start, end)
        )
        refs.append(
            MiniMaxH3VideoReference(
                frames=frames,
                fps=24,
                audio=None if audio is None else torch.from_numpy(audio),
                sample_rate=rate,
            )
        )
    for path in c.get("reference_audios", []):
        data = read_audio(path, rate, 0, 15)
        if data is None:
            raise ValueError("无法读取参考音频")
        refs.append(MiniMaxH3AudioReference(audio=torch.from_numpy(data), sample_rate=rate))
    return refs


def convert(c):
    """Fallback when the user has PyAV installed without standalone FFmpeg tools."""
    mode = c["operation"]
    if mode == "restyle-pack":
        from PIL import ImageOps

        def read():
            for index in range(1, c["count"] + 1):
                with Image.open(Path(c["folder"]) / f"{c['track']}-{index:04d}.png", formats=["PNG"]) as src:
                    image = src.convert("RGB")
                    yield ImageOps.invert(image) if c["negative"] else image

        write_video(c["output"], read(), c["fps"])
        return probe(c["output"])
    path = c["input"]
    meta = probe(path)
    if mode == "restyle-input":
        number = 0
        for frame in iter_frames(path, end=min(121 / 30, meta["duration_s"]), fps=30, fit=(832, 480)):
            number += 1
            frame.save(Path(c["output"]) / f"v-{number:04d}.png", "PNG")
            if number == 121:
                break
        return dict(count=number, duration_s=meta["duration_s"])
    if mode == "probe":
        return meta
    out = c["output"]
    duration = meta["duration_s"]
    if mode == "frame":
        start = min(float(c["start"]), max(0, duration - 1 / meta["fps"]))
        frame = next(iter_frames(path, start=max(0, start - 0.5 / meta["fps"]), end=duration), None)
        if frame is None:
            raise ValueError("找不到指定帧")
        if c.get("max_px"):
            size = int(c["max_px"])
            frame.thumbnail((size, size), Image.Resampling.LANCZOS)
        frame.save(out, "PNG")
    elif mode == "audio-input":
        import wave

        pcm = read_audio(path, 24000, c["start"], c["end"], mono=True)
        if pcm is None or not pcm.size:
            raise ValueError("所选片段没有音轨")
        with wave.open(out, "wb") as wav:
            wav.setnchannels(1)
            wav.setsampwidth(2)
            wav.setframerate(24000)
            wav.writeframes((pcm.clip(-1, 1) * 32767).round().astype("<i2").tobytes())
    elif mode == "gif":
        if duration > 60:
            raise ValueError("请截取一分钟内的片段，或安装 FFmpeg 后导出 GIF")
        with av.open(out, "w", format="gif", options={"loop": "0"}) as container:
            stream = container.add_stream("gif", rate=12)
            stream.pix_fmt = "rgb8"
            size = 0
            for i, image in enumerate(iter_frames(path, end=duration, fps=12, limit=14400)):
                image.thumbnail((640, 640), Image.Resampling.LANCZOS)
                if not i:
                    stream.width, stream.height = image.size
                for packet in stream.encode(av.VideoFrame.from_image(image)):
                    size += packet.size
                    if size > MAX_OUTPUT:
                        raise ValueError("GIF 过大，请缩短视频")
                    container.mux(packet)
            for packet in stream.encode():
                container.mux(packet)
    elif mode in ("mp4", "webm"):
        if duration > 600:
            raise ValueError("长视频转码请先安装 FFmpeg")
        fps = min(120, max(1, round(meta["fps"])))
        audio = read_audio(path, 48000, 0, duration) if meta["has_audio"] else None
        fit = (meta["width"] // 2 * 2, meta["height"] // 2 * 2)
        frames = iter_frames(path, end=duration, fps=fps, fit=fit, limit=144000)
        write_video(out, frames, fps, audio, 48000, webm=mode == "webm")
        return probe(out)
    else:
        raise ValueError("不支持此视频操作")
    return dict(ready=True)
