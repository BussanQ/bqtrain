"""Cosmos 3 edge-guided transfer on clips staged by Go."""

from pathlib import Path

import torch
from PIL import Image

from video_io import probe, write_video


@torch.inference_mode()
def transfer(c, backend, emit):
    from diffusers import Cosmos3OmniModularPipeline, UniPCMultistepScheduler

    device = (
        "cuda"
        if backend in ("cuda", "rocm")
        else "xpu"
        if backend == "xpu"
        else "mps"
        if backend == "mlx" and torch.backends.mps.is_available()
        else "cpu"
    )
    dtype = torch.float32 if device == "cpu" else torch.bfloat16
    directory = Path(c["folder"])
    control = []
    for i in range(1, c["num_frames"] + 1):
        with Image.open(directory / f"control-{i:04d}.png", formats=["PNG"]) as src:
            control.append(src.convert("RGB"))
    pipe = Cosmos3OmniModularPipeline.from_pretrained(
        c["base_model"], dtype=dtype, local_files_only=True, trust_remote_code=False
    )
    from picture import check_component_sources

    check_component_sources(pipe, c["base_model"])
    pipe.load_components(dtype=dtype)
    pipe.enable_safety_checker()
    scheduler = UniPCMultistepScheduler.from_config(
        pipe.scheduler.config, flow_shift=10.0, use_karras_sigmas=False
    )
    pipe.update_components(scheduler=scheduler)
    if device == "cuda" and c.get("memory_mode") in ("balanced", "low_vram"):
        if c["memory_mode"] == "low_vram" and hasattr(pipe, "enable_sequential_cpu_offload"):
            pipe.enable_sequential_cpu_offload()
        else:
            pipe.enable_model_cpu_offload()
    else:
        pipe.to(device)
    generator = torch.Generator(device="cpu" if device == "mps" else device).manual_seed(c["seed"])
    emit("progress", phase="generate", step=0, total=35)
    frames = pipe(
        prompt=c["prompt"],
        negative_prompt='{"caption":"abrupt scene changes, unstable motion, flicker"}',
        control_videos={"edge": control},
        width=c["width"],
        height=c["height"],
        fps=float(c["fps"]),
        num_frames=c["num_frames"],
        num_inference_steps=35,
        guidance_scale=3.0,
        control_guidance=1.5,
        generator=generator,
        output="videos",
    )
    emit("progress", phase="export", step=35, total=35)
    output = directory / "output.mp4"
    write_video(output, frames, c["fps"])
    return probe(output)
