"""CPU Swin2SR inference with a fixed-size context border around each tile."""

import numpy as np
import torch
from PIL import Image


@torch.inference_mode()
def enlarge(c, emit):
    from transformers import Swin2SRForImageSuperResolution

    torch.set_num_threads(min(4, torch.get_num_threads()))
    net = Swin2SRForImageSuperResolution.from_pretrained(
        c["folder"], local_files_only=True, use_safetensors=True, dtype=torch.float32
    ).eval()
    scale = int(net.config.upscale)
    if scale not in (2, 4):
        raise ValueError("未识别的超分辨率模型")
    with Image.open(c["input"], formats=["PNG"]) as image:
        image = image.convert("RGB")
    w, h = image.size
    out = Image.new("RGB", (c["width"], c["height"]))

    def target(x, y):
        return (round(x * out.width / w), round(y * out.height / h))

    n = 192
    border = 24
    total = ((w + n - 1) // n) * ((h + n - 1) // n)
    step = 0
    for y in range(0, h, n):
        for x in range(0, w, n):
            right, bottom = min(x + n, w), min(y + n, h)
            dx, dy = max(0, x - border), max(0, y - border)
            raw = np.asarray(image.crop((dx, dy, min(w, right + border), min(h, bottom + border))))
            pad = ((-raw.shape[0]) % 8, (-raw.shape[1]) % 8)
            rgb = np.pad(raw, ((0, pad[0]), (0, pad[1]), (0, 0)), mode="reflect")
            pixels = torch.from_numpy(rgb).float().permute(2, 0, 1).unsqueeze(0) / 255
            output = net(pixel_values=pixels).reconstruction[0].clamp(0, 1).mul(255).round().byte()
            result = Image.fromarray(output.permute(1, 2, 0).numpy())
            left, top = target(x, y)
            end_x, end_y = target(right, bottom)
            box = ((x - dx) * scale, (y - dy) * scale, (right - dx) * scale, (bottom - dy) * scale)
            tile = result.resize((end_x - left, end_y - top), Image.Resampling.LANCZOS, box=box)
            out.paste(tile, (left, top))
            step += 1
            emit("progress", phase="upscale", fraction=step / total, step=step, total_steps=total)
    out.save(c["output"], "PNG")
    return dict(width=out.width, height=out.height)
