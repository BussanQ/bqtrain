"""Run a local speech model on the bounded mono WAV prepared by Go."""

import wave


def sections(samples, rate):
    import numpy as np

    start = 0
    while start < len(samples):
        end = min(start + rate * 29, len(samples))
        if end != len(samples):
            # Prefer a quiet 50 ms boundary instead of cutting a word.
            step = rate // 20
            search = start + 24 * rate
            tail = samples[search:end].reshape(-1, step)
            index = int(np.argmin(np.mean(tail**2, axis=1)))
            end = search + index * step + step // 2
        yield start, end
        start = end


def transcribe(c, backend, emit):
    import numpy as np
    import torch
    from transformers import WhisperForConditionalGeneration, WhisperProcessor, pipeline

    with wave.open(c["input"], "rb") as stream:
        rate = stream.getframerate()
        if stream.getnchannels() != 1 or stream.getsampwidth() != 2 or rate != 16000:
            raise ValueError("转写输入应为单声道 16 kHz 音频")
        samples = np.frombuffer(stream.readframes(stream.getnframes()), dtype="<i2").astype(np.float32) / 32768
    device = "cpu"
    if c.get("device") != "cpu":
        if backend in ("cuda", "rocm") and torch.cuda.is_available():
            device = "cuda"
        elif backend == "xpu" and torch.xpu.is_available():
            device = "xpu"
        elif backend == "mlx" and torch.backends.mps.is_available():
            device = "mps"
    if c.get("device") == "gpu" and device == "cpu":
        raise ValueError("未检测到可用的语音加速设备")
    torch.set_num_threads(min(torch.get_num_threads(), 4))
    dtype = torch.float32 if device in ("cpu", "mps") else torch.float16
    emit("progress", phase="loading_model")
    options = dict(local_files_only=True, trust_remote_code=False)
    model = WhisperForConditionalGeneration.from_pretrained(
        c["folder"], dtype=dtype, use_safetensors=True, **options
    )
    processor = WhisperProcessor.from_pretrained(c["folder"], **options)
    engine = pipeline(
        "automatic-speech-recognition",
        model=model,
        tokenizer=processor.tokenizer,
        feature_extractor=processor.feature_extractor,
        device=device,
    )
    kwargs = {"task": "translate" if c.get("translate") else "transcribe", "do_sample": False}
    lang = c.get("language", "")
    if lang and lang != "auto":
        kwargs["language"] = lang.lower()
    if c.get("accent"):
        kwargs["prompt_ids"] = processor.get_prompt_ids(c["accent"], return_tensors="pt").to(device)[-150:]
    timed = bool(c.get("timestamps"))
    text, segments = [], []

    def windows():
        for turn in c.get("turns") or [dict(start_sample=0, end_sample=len(samples))]:
            a, b = turn["start_sample"], turn["end_sample"]
            for i, j in sections(samples[a:b], rate):
                yield a + i, a + j, turn.get("speaker_id", "")

    estimated = False
    for start, end, speaker in windows():
        section = samples[start:end]
        if len(section) < rate // 20 or np.max(np.abs(section)) < 1e-4:
            continue
        result = engine(section, return_timestamps=timed, return_language=True, **kwargs)
        current = result["text"].strip()
        if current:
            text.append(current)
        before = len(segments)
        for row in result.get("chunks", []):
            if row.get("language") and (not lang or lang == "auto"):
                lang = row["language"]
            if timed and row.get("timestamp") and row.get("text", "").strip():
                left, right = row["timestamp"]
                left = min(end / rate, start / rate + max(0, left or 0))
                right = min(end / rate, start / rate + (right if right is not None else len(section) / rate))
                if right > left:
                    segments.append(dict(start=left, end=right, text=row["text"].strip(), speaker=speaker))
        if timed and current and len(segments) == before:
            estimated = True
            segments.append(dict(start=start / rate, end=end / rate, text=current, speaker=speaker))
        emit(
            "progress",
            phase="transcribing",
            processed_seconds=end / rate,
            duration=len(samples) / rate,
            text=" ".join(text),
        )
    return dict(text=" ".join(text), language=lang, segments=segments, device=device, approximate=estimated)
