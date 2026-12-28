"""Translate validated BQTrain options into the selected Diffusers pipeline's API."""

import inspect
from pathlib import Path


def configure_schedule(pipe, c):
    import diffusers

    family = c["model_family"]
    sampler = c.get("sampler", "default")
    schedule = c.get("schedule_type", "")
    params = {}
    if sampler not in ("", "default") or schedule:
        scheduler = pipe.scheduler
        cls = type(scheduler)
        if family in {"sd15", "sdxl"}:
            cls = {
                "euler": diffusers.EulerDiscreteScheduler,
                "euler_a": diffusers.EulerAncestralDiscreteScheduler,
                "dpmpp_2m": diffusers.DPMSolverMultistepScheduler,
                "dpmpp_2m_sde": diffusers.DPMSolverMultistepScheduler,
                "unipc_2m": diffusers.UniPCMultistepScheduler,
            }.get(sampler, cls)
            if sampler in ("dpmpp_2m", "dpmpp_2m_sde", "unipc_2m"):
                params.update(solver_order=2)
                if sampler != "unipc_2m":
                    params["algorithm_type"] = "sde-dpmsolver++" if sampler.endswith("_sde") else "dpmsolver++"
        elif sampler not in ("", "default"):
            if sampler != "euler" or "FlowMatch" not in cls.__name__:
                raise ValueError("此管线不能使用所选采样器，请选择默认采样器")
            cls = diffusers.FlowMatchEulerDiscreteScheduler
        if schedule:
            supported = inspect.signature(cls.__init__).parameters
            if schedule == "uniform" and "timestep_spacing" in supported:
                params["timestep_spacing"] = "linspace"
            elif schedule in ("karras", "exponential") and "use_" + schedule + "_sigmas" not in supported:
                raise ValueError("所选采样器不支持该调度器")
            elif schedule == "uniform" and "use_karras_sigmas" not in supported:
                raise ValueError("该管线不支持均匀调度")
            for kind in ("karras", "exponential", "beta"):
                field = "use_" + kind + "_sigmas"
                if field in supported:
                    params[field] = kind == schedule
        pipe.scheduler = cls.from_config(scheduler.config, **params)
    for name, shift in (
        ("scheduler", c.get("flow_shift", c.get("shift"))),
        ("audio_scheduler", c.get("audio_flow_shift")),
    ):
        changes = {}
        if name == "scheduler":
            changes.update({k: c[k] for k in ("base_shift", "max_shift") if c.get(k) is not None})
        if not changes and shift is None:
            continue
        scheduler = getattr(pipe, name, None)
        if scheduler is None:
            raise ValueError("该模型没有对应调度器")
        fields = inspect.signature(type(scheduler).__init__).parameters
        if shift is not None:
            changes["flow_shift" if "flow_shift" in fields else "shift"] = float(shift)
            if "use_dynamic_shifting" in fields:
                changes["use_dynamic_shifting"] = False
        elif changes:
            changes["use_dynamic_shifting"] = True
        if changes.keys() - fields.keys():
            raise ValueError("此调度器不支持指定的偏移")
        tuned = type(scheduler).from_config(scheduler.config, **changes)
        if hasattr(pipe, "update_components"):
            pipe.update_components(**{name: tuned})
        else:
            setattr(pipe, name, tuned)


def canny(image):
    import numpy as np
    from PIL import Image, ImageFilter

    src = np.asarray(image.convert("L").filter(ImageFilter.GaussianBlur(1)), dtype=np.float32)
    top, mid, bottom = src[:-2], src[1:-1], src[2:]
    gx = (top[:, 2:] - top[:, :-2]) + 2 * (mid[:, 2:] - mid[:, :-2]) + bottom[:, 2:] - bottom[:, :-2]
    gy = (bottom[:, 2:] - top[:, 2:]) + 2 * (bottom[:, 1:-1] - top[:, 1:-1]) + bottom[:, :-2] - top[:, :-2]
    mag = np.hypot(gx, gy)
    theta = np.rint(np.arctan2(gy, gx) * 4 / np.pi).astype(np.int8) % 4
    edges = np.zeros_like(theta, dtype=bool)
    padded = np.pad(mag, 1)
    h, w = mag.shape
    for sector, (y, x) in enumerate(((0, 1), (1, 1), (1, 0), (1, -1))):
        a = padded[1 + y : 1 + y + h, 1 + x : 1 + x + w]
        b = padded[1 - y : 1 - y + h, 1 - x : 1 - x + w]
        edges |= (theta == sector) & (mag >= a) & (mag > b)
    weak = edges & (mag >= 65)
    selected = edges & (mag >= 145)
    for _ in range(24):
        grown = (
            np.asarray(Image.fromarray(selected.astype(np.uint8)).filter(ImageFilter.MaxFilter(3)), dtype=bool)
            & weak
        )
        if np.array_equal(grown, selected):
            break
        selected = grown
    return Image.fromarray(np.pad(selected.astype(np.uint8) * 255, 1)).convert("RGB")


def attach_control(pipe, c, args):
    import diffusers
    from PIL import Image

    control = c["controlnet"]
    family = c["model_family"]
    regular = family in {"sd15", "sdxl"}
    name, root = {
        "sd15": ("ControlNetModel", "StableDiffusionControlNet"),
        "sdxl": ("ControlNetModel", "StableDiffusionXLControlNet"),
        "flux": ("FluxControlNetModel", "FluxControlNet"),
        "qwen-image": ("QwenImageControlNetModel", "QwenImageControlNet"),
    }[family]
    kind = (
        "Inpaint" if args.get("mask_image") is not None else "Img2Img" if args.get("image") is not None else ""
    )
    cls = getattr(diffusers, root + kind + "Pipeline", None)
    if not cls:
        raise ValueError("该系列的 ControlNet 不支持所选工作流")
    model = getattr(diffusers, name)
    network = pipe.unet if regular else pipe.transformer
    path = Path(control["file"])
    opts = dict(torch_dtype=network.dtype, use_safetensors=True, local_files_only=True)
    if path.is_dir():
        controlnet = model.from_pretrained(str(path), **opts)
    else:
        if not hasattr(model, "from_single_file"):
            raise ValueError("该 ControlNet 需要完整 Diffusers 目录")
        controlnet = model.from_single_file(str(path), **opts)
    controlnet.to(network.device)
    pipe = cls.from_pipe(pipe, controlnet=controlnet)
    with Image.open(control["image"], formats=["PNG"]) as im:
        image = im.convert("RGB").resize((c["width"], c["height"]), Image.Resampling.LANCZOS)
    if control["kind"] == "canny":
        image = canny(image)
    args["control_image" if kind or not regular else "image"] = image
    args["controlnet_conditioning_scale"] = float(control["weight"])
    if (
        "control_mode" in inspect.signature(pipe.__call__).parameters
        and getattr(controlnet.config, "guidance_embeds", False)
        and control.get("mode") is not None
    ):
        args["control_mode"] = control["mode"]
    return pipe


def apply_generation_options(pipe, c, args):
    import torch

    configure_schedule(pipe, c)
    family = c["model_family"]
    fields = inspect.signature(pipe.__call__).parameters
    for key, target in (("clip_skip", "clip_skip"), ("cfg_rescale", "guidance_rescale")):
        if c.get(key) is not None:
            if target not in fields:
                raise ValueError("此管线不支持 " + key)
            args[target] = c[key]
    if c.get("inpaint_only_masked"):
        if args.get("mask_image") is None or "padding_mask_crop" not in fields:
            raise ValueError("请使用支持局部裁剪的重绘管线，并提供蒙版")
        args["padding_mask_crop"] = c.get("inpaint_padding", 32)
    if c.get("variation_strength", 0) > 0:
        if family not in ("sd15", "sdxl") or "latents" not in fields or c.get("image"):
            raise ValueError("种子变体需要 SD 1.5 或 SDXL 文生图")
        if c.get("variation_seed") is None:
            raise ValueError("请提供变体种子")
        g = args["generator"]
        generator = torch.Generator(device=g.device).manual_seed(c["variation_seed"])
        shape = (
            1,
            pipe.unet.config.in_channels,
            c["height"] // pipe.vae_scale_factor,
            c["width"] // pipe.vae_scale_factor,
        )
        a = torch.randn(shape, generator=g, device=g.device)
        b = torch.randn(shape, generator=generator, device=g.device)
        fraction = c["variation_strength"]
        cosine = torch.nn.functional.cosine_similarity(a.flatten(), b.flatten(), dim=0).clamp(-1, 1)
        theta = torch.acos(cosine)
        noise = (
            (1 - fraction) * a + fraction * b
            if abs(float(cosine)) > 0.9995
            else (torch.sin((1 - fraction) * theta) * a + torch.sin(fraction * theta) * b) / torch.sin(theta)
        )
        args["latents"] = noise.to(dtype=pipe.unet.dtype)
    if c.get("cfg_interval_end") is not None:
        if family not in ("sd15", "sdxl") or "callback_on_step_end_tensor_inputs" not in fields:
            raise ValueError("分段引导需要支持逐步回调的 SD 1.5 或 SDXL 管线")
        if not hasattr(type(pipe), "do_classifier_free_guidance"):
            raise ValueError("此管线不支持分段引导")
        items = ["latents", "prompt_embeds"]
        if family == "sdxl":
            items += ["add_text_embeds", "add_time_ids"]
        args["callback_on_step_end_tensor_inputs"] = items


def latent_preview(latents):
    import io
    import base64
    from PIL import Image
    import torch.nn.functional as F

    # A low-cost view of the latent denoising state. This avoids decoding the
    # full VAE between steps, and also works during model CPU offload.
    if latents is None or latents.ndim not in (4, 5) or latents.shape[1] < 3:
        return None
    grid = latents[:1, :3].detach()
    if grid.ndim == 5:
        grid = grid[:, :, grid.shape[2] // 2]
    factor = min(8, 320 / max(grid.shape[-2:]))
    grid = F.interpolate(grid.float(), scale_factor=factor, mode="bilinear", align_corners=False)
    grid = (grid - grid.mean()) / (grid.std() + 1e-6)
    image = Image.fromarray((grid[0].permute(1, 2, 0).clamp(-2, 2) * 55 + 127).byte().cpu().numpy())
    buffer = io.BytesIO()
    image.save(buffer, "JPEG", quality=76)
    return base64.b64encode(buffer.getvalue()).decode()
