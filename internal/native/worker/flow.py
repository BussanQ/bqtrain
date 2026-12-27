"""Flow-matching objectives for Diffusers text-to-image and text-to-video models."""

import torch
from PIL import Image, ImageOps

VIDEO_EXTENSIONS = {
    ".mp4": "mov",
    ".mov": "mov",
    ".m4v": "mov",
    ".webm": "matroska",
    ".mkv": "matroska",
    ".avi": "avi",
}


def bucket_size(file, size, video):
    # Group similar aspect ratios at approximately the requested pixel
    # budget. Use multiples that work with the VAE and patch projection.
    import math

    if video:
        import av

        with file.open("rb") as src, av.open(src, format=VIDEO_EXTENSIONS[file.suffix.lower()]) as stream:
            track = stream.streams.video[0]
            width, height = track.width, track.height
    else:
        with Image.open(file) as image:
            width, height = image.size
            if image.getexif().get(274) in (5, 6, 7, 8):
                width, height = height, width
    factor = math.sqrt(max(0.25, min(4, width / max(1, height))))
    multiple = 64 if size >= 256 else 16

    def align(x):
        return max(64, min(2048, round(x / multiple) * multiple))

    return align(size * factor), align(size / factor)


def read_pixels(file, dimensions, center, flip, frames):
    import numpy as np

    def transform(image):
        image = ImageOps.fit(ImageOps.exif_transpose(image).convert("RGB"), dimensions, centering=center)
        if flip:
            image = ImageOps.mirror(image)
        return torch.tensor(np.asarray(image).copy()).permute(2, 0, 1).float() / 127.5 - 1

    if not frames:
        with Image.open(file) as image:
            return transform(image)
    import av

    # File objects plus an explicit container format avoid URL and playlist
    # handling. Use the same crop and mirror decision for every frame.
    with file.open("rb") as src, av.open(src, format=VIDEO_EXTENSIONS[file.suffix.lower()]) as video:
        clip = []
        for frame in video.decode(video=0):
            clip.append(transform(frame.to_image()))
            if len(clip) >= frames:
                break
    if len(clip) < frames:
        raise ValueError(f"视频 {file.name} 不足 {frames} 帧，请减小采样帧数")
    return torch.stack(clip, dim=1)


def normalize_latents(pipe, family, z):
    config = pipe.vae.config
    if family == "wan":
        mean = z.new_tensor(config.latents_mean).view(1, -1, 1, 1, 1)
        std = z.new_tensor(config.latents_std).view(1, -1, 1, 1, 1)
        return (z - mean) / std
    return (z - (getattr(config, "shift_factor", None) or 0)) * config.scaling_factor


def conditioning(pipe, family, prompt, device):
    if family == "flux":
        text, pooled, ids = pipe.encode_prompt(prompt=prompt, device=device, max_sequence_length=256)
        return text, pooled, ids
    options = dict(prompt=prompt, device=device, do_classifier_free_guidance=False)
    if family != "wan":
        options["num_images_per_prompt"] = 1
    if family == "sd3":
        options.update(prompt_2=None, prompt_3=None)
    embeds = pipe.encode_prompt(**options)
    return embeds[0], embeds[2] if family in ("sd3", "sdxl") else None, None


def flow_loss(c, pipe, data):
    family = c["model_family"]
    latents = torch.cat([d[0] for d in data])
    text = torch.cat([d[1] for d in data])
    batch = len(data)
    device = latents.device
    dtype = latents.dtype
    t = torch.rand(batch, device=device)
    shift = c.get("flow_shift")
    if not isinstance(shift, (int, float)):
        shift = getattr(pipe.scheduler.config, "shift", 1.0)
    sigma = shift * t / (1 + (shift - 1) * t)
    scale = sigma.view(batch, *([1] * (latents.ndim - 1))).to(dtype)
    noise = torch.randn_like(latents)
    noisy = (1 - scale) * latents + scale * noise
    target = noise - latents
    inputs = dict(
        encoder_hidden_states=text,
        hidden_states=noisy,
        timestep=sigma * pipe.scheduler.config.num_train_timesteps,
        return_dict=False,
    )
    if family in ("sd3", "flux"):
        inputs["pooled_projections"] = torch.cat([d[2] for d in data])
    if family == "flux":
        _, channels, height, width = latents.shape
        inputs.update(
            hidden_states=pipe._pack_latents(noisy, batch, channels, height, width),
            img_ids=pipe._prepare_latent_image_ids(batch, height // 2, width // 2, device, dtype),
            txt_ids=data[0][3],
            timestep=sigma,
        )
        target = pipe._pack_latents(target, batch, channels, height, width)
        if pipe.transformer.config.guidance_embeds:
            inputs["guidance"] = torch.ones(batch, device=device, dtype=dtype)
    prediction = pipe.transformer(**inputs)[0]
    loss = (prediction.float() - target.float()).square().flatten(1).mean(1)
    if c.get("weighting_scheme") == "bell":
        loss *= 6 * sigma * (1 - sigma)
    return loss.mean()
