"""One computation requested by Go. No server, task queue or persistent session."""

import json
import os
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).parent))
os.umask(0o077)


def memory_peaks():
    peaks = {}
    if os.name == "posix":
        import resource

        rss = resource.getrusage(resource.RUSAGE_SELF).ru_maxrss
        peaks["host_peak_rss_bytes"] = rss if sys.platform == "darwin" else rss * 1024
    if (mx := sys.modules.get("mlx.core")) is not None and hasattr(mx, "get_peak_memory"):
        peaks["gpu_peak_allocated_bytes"] = mx.get_peak_memory()
    if (torch := sys.modules.get("torch")) is not None and torch.cuda.is_initialized():
        peaks["gpu_peak_allocated_bytes"] = sum(
            torch.cuda.max_memory_allocated(i) for i in range(torch.cuda.device_count())
        )
        peaks["gpu_peak_reserved_bytes"] = sum(
            torch.cuda.max_memory_reserved(i) for i in range(torch.cuda.device_count())
        )
    if torch is not None and hasattr(torch, "xpu") and torch.xpu.is_initialized():
        peaks["gpu_peak_allocated_bytes"] = sum(
            torch.xpu.max_memory_allocated(i) for i in range(torch.xpu.device_count())
        )
        peaks["gpu_peak_reserved_bytes"] = sum(
            torch.xpu.max_memory_reserved(i) for i in range(torch.xpu.device_count())
        )
    return peaks


def emit(event, **values):
    if event == "progress":
        values["memory_peaks"] = memory_peaks()
    line = json.dumps(dict(event=event, **values), ensure_ascii=False, allow_nan=False)
    print("\nBQ_EVENT " + line, flush=True)


def watch_parent(parent):
    # The parent normally cancels the process group. A crash cannot leave
    # an orphaned worker updating a run after the desktop has restarted.
    import signal
    import time

    while os.getppid() == parent:
        time.sleep(1)
    if os.name == "posix" and os.getpgrp() == os.getpid():
        os.killpg(os.getpgrp(), signal.SIGKILL)
    os._exit(1)


def runtime(backend):
    import importlib.metadata as metadata

    versions = {}
    required = {"datasets", "safetensors", "transformers", "torch", "peft", "accelerate"}
    if backend == "mlx":
        required.update(("mlx", "mlx-lm"))
    if backend in ("cuda", "rocm", "xpu"):
        required.update(("unsloth", "unsloth_zoo"))
    if backend == "cuda":
        required.add("bitsandbytes")
    optional = {
        "trl",
        "laya",
        "diffusers",
        "av",
        "sentence-transformers",
        "soundfile",
        "s3fs",
        "gguf",
        "wandb",
        "tensorboard",
        "tensorboardX",
        "pillow",
        "torchao",
        "llmcompressor",
        "compressed-tensors",
    }
    if backend == "mlx":
        optional.update(("unsloth", "unsloth_zoo"))
    for name in sorted(required | optional):
        try:
            versions[name] = metadata.version(name)
        except metadata.PackageNotFoundError:
            pass
    return dict(
        backend=backend,
        python=sys.version.split()[0],
        versions=versions,
        missing=sorted(required - versions.keys()),
        optional=sorted(optional - versions.keys()),
    )


def run(operation, data):
    if data.get("parent"):
        import threading

        threading.Thread(target=watch_parent, args=(data["parent"],), daemon=True).start()
    if operation == "runtime":
        return runtime(data["backend"])
    if operation == "compression-probe":
        from compression import capabilities

        return capabilities()
    if operation == "compress":
        from compression import compress

        return compress(data["config"], data["backend"])
    config = data["config"]
    if data.get("token"):
        os.environ["HF_TOKEN"] = data["token"]
    if operation in ("train", "preview", "export", "diffusion", "render"):
        from review import apply_review

        apply_review(operation, data)
    if config.get("enable_wandb") and config.get("wandb_token"):
        os.environ["WANDB_API_KEY"] = config["wandb_token"]
    if operation == "transcribe":
        from voice import transcribe

        return transcribe(config, data["backend"], emit)
    if operation == "upscale":
        from upscale import enlarge

        return enlarge(config, emit)
    if operation == "media-convert":
        from video_io import convert

        return convert(config)
    if operation in ("render", "transfer"):
        if config.get("_guardrail"):
            sys.path.append(config["_guardrail"])
            os.environ["TORCH_FORCE_WEIGHTS_ONLY_LOAD"] = "1"
        if operation == "transfer":
            from transfer import transfer

            return transfer(config, data["backend"], emit)
        from picture import render

        return render(config, data["backend"], emit)
    if operation == "decision":
        from decision import score

        return score(config, data["backend"])
    if operation == "preview":
        from samples import preview

        return preview(config)
    if operation == "publish":
        from convert import publish

        return publish(config)
    if operation == "export":
        from convert import export

        return export(config, data["backend"])
    if operation == "draft":
        from drafter import train
    elif operation == "diffusion":
        from diffusion import train
    elif operation == "train":
        if data["backend"] == "mlx" and not any(
            config.get(key) for key in ("is_embedding", "is_dataset_image", "is_dataset_audio", "is_decision")
        ):
            from apple import train
        else:
            from finetune import train
    else:
        raise ValueError("未知计算操作")
    return train(config, data["backend"], emit)


if __name__ == "__main__":
    try:
        emit("result", **run(sys.argv[1], json.load(sys.stdin)))
    except Exception as exc:
        emit("error", message=f"{type(exc).__name__}: {exc}")
        sys.exit(1)
