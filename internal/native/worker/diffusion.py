"""One local Diffusers LoRA computation, with no HTTP or job scheduler."""

import json
import math
import random
import shutil
from pathlib import Path


def train(c, backend, emit):
    import torch
    import torch.nn.functional as F
    from diffusers import (
        DDPMScheduler,
        StableDiffusionPipeline,
        StableDiffusionXLPipeline,
    )
    from diffusers.optimization import get_scheduler
    from diffusers.training_utils import compute_snr
    from diffusers.utils import (
        convert_state_dict_to_diffusers,
        convert_unet_state_dict_to_peft,
    )
    from flow import (
        VIDEO_EXTENSIONS,
        bucket_size,
        conditioning,
        flow_loss,
        normalize_latents,
        read_pixels,
    )
    from peft import LoraConfig, get_peft_model_state_dict, set_peft_model_state_dict
    from safetensors.torch import load_file

    folder, out = Path(c["data_dir"]), Path(c["output_dir"])
    family = c["model_family"]
    flow = family in ("wan", "sd3", "flux")
    frames = c.get("num_frames", 17) if family == "wan" else 0
    extensions = VIDEO_EXTENSIONS if frames else (".jpg", ".jpeg", ".webp", ".png", ".bmp")
    files = sorted(
        f for f in folder.iterdir() if f.is_file() and not f.is_symlink() and f.suffix.lower() in extensions
    )
    if not files:
        raise ValueError("没有可用训练视频" if frames else "没有可用训练图片")
    seed = c.get("seed", 42)
    torch.manual_seed(seed)
    rng = random.Random(seed)
    size = c.get("resolution", 1024)
    batch, accumulation = c.get("train_batch_size", 1), c.get("gradient_accumulation_steps", 1)
    groups = {}
    for file in files:
        dimensions = bucket_size(file, size, frames) if c.get("bucketing") else (size, size)
        groups.setdefault(dimensions, []).append(file)

    def batches(epoch):
        # Every sample appears once per epoch. No cross-bucket padding or
        # duplicate draws for incomplete batches at the end of a group.
        order = random.Random(seed + epoch)
        result = []
        for dimensions, group in groups.items():
            shuffled = group.copy()
            order.shuffle(shuffled)
            result.extend((dimensions, shuffled[i : i + batch]) for i in range(0, len(group), batch))
        order.shuffle(result)
        return result

    epoch_steps = math.ceil(sum(math.ceil(len(group) / batch) for group in groups.values()) / accumulation)
    steps = c["num_epochs"] * epoch_steps if c.get("num_epochs") else c.get("train_steps", 500)
    device = "cuda" if backend == "cuda" else "cpu"
    dtype = torch.float32
    if device == "cuda":
        dtype = {"bf16": torch.bfloat16, "fp16": torch.float16}.get(c.get("mixed_precision"), dtype)
    xl = c["model_family"] == "sdxl"
    if family == "flux":
        from diffusers import FluxPipeline as cls
    elif family == "sd3":
        from diffusers import StableDiffusion3Pipeline as cls
    elif family == "wan":
        from diffusers import WanPipeline as cls
    else:
        cls = StableDiffusionXLPipeline if xl else StableDiffusionPipeline
    emit("phase", phase="loading_model", message="正在加载扩散基座")
    if device == "cuda":
        torch.backends.cuda.matmul.allow_tf32 = bool(c.get("enable_tf32"))
    loader = cls.from_pretrained
    if not flow and str(c["base_model"]).lower().endswith(".safetensors"):
        loader = cls.from_single_file
    pipe = loader(c["base_model"], torch_dtype=dtype, use_safetensors=True).to(device)
    if family == "wan" and getattr(pipe, "transformer_2", None) is not None:
        raise ValueError("请选择单个 Transformer 的 Wan 2.1 文生视频基座")
    network = pipe.transformer if flow else pipe.unet
    pipe.set_progress_bar_config(disable=True)
    pipe.vae.to(dtype=torch.float32)
    for component in (
        pipe.vae,
        pipe.text_encoder,
        getattr(pipe, "text_encoder_2", None),
        getattr(pipe, "text_encoder_3", None),
        network,
    ):
        if component is not None:
            component.requires_grad_(False)
    if not flow:
        noise_scheduler = DDPMScheduler.from_config(pipe.scheduler.config)
    rank = c.get("lora_rank", 16)
    target = c.get("lora_target_modules") or ["to_k", "to_q", "to_v", "to_out.0"]
    adapter = LoraConfig(
        r=rank,
        lora_alpha=c.get("lora_alpha") or rank,
        lora_dropout=c.get("lora_dropout", 0),
        target_modules=target,
        init_lora_weights="gaussian",
    )
    network.add_adapter(adapter)
    if c.get("gradient_checkpointing"):
        network.enable_gradient_checkpointing()
    params = [p for p in network.parameters() if p.requires_grad]
    for p in params:
        p.data = p.data.float()
    opt = torch.optim.AdamW(params, lr=float(c["learning_rate"]))
    schedule = get_scheduler(
        c.get("lr_scheduler", "constant"),
        opt,
        num_warmup_steps=c.get("lr_warmup_steps", 0),
        num_training_steps=steps,
    )
    decay = c.get("ema_decay") or 0
    moving = [p.detach().clone() for p in params] if decay else []
    start = 0
    if c.get("resume_from_checkpoint"):
        resume = Path(c["resume_from_checkpoint"])
        state = json.loads((resume / "bq_state.json").read_text())
        start = state["step"]
        if start >= steps:
            raise ValueError("总步数必须大于检查点步数")
        saved = load_file(str(resume / "pytorch_lora_weights.safetensors"))
        prefix = "transformer." if flow else "unet."
        keys = {k.removeprefix(prefix): v for k, v in saved.items() if k.startswith(prefix)}
        if not keys:
            raise ValueError("检查点不含所选模型的适配器")
        result = set_peft_model_state_dict(network, keys if flow else convert_unet_state_dict_to_peft(keys))
        if result.unexpected_keys or any("lora_" in key for key in result.missing_keys):
            raise ValueError("适配器结构与检查点不一致")
        state = torch.load(resume / "optimizer.pt", map_location="cpu", weights_only=True)
        opt.load_state_dict(state["optimizer"])
        schedule.load_state_dict(state["scheduler"])
        if decay:
            if len(state.get("ema", [])) != len(params):
                raise ValueError("EMA 状态不匹配")
            moving = [v.to(device) for v in state["ema"]]

    def save(dest):
        weights = get_peft_model_state_dict(network)
        if flow:
            cls.save_lora_weights(
                save_directory=dest, transformer_lora_layers=weights, safe_serialization=True
            )
        else:
            cls.save_lora_weights(
                save_directory=dest,
                unet_lora_layers=convert_state_dict_to_diffusers(weights),
                safe_serialization=True,
            )

    cache = {}
    annotations = {}
    meta = folder / "metadata.jsonl"
    if meta.is_file() and not meta.is_symlink() and meta.stat().st_size <= 16 << 20:
        for line in meta.read_text(encoding="utf-8").splitlines():
            if not line.strip():
                continue
            row = json.loads(line)
            name = row.get("file_name", row.get("filename"))
            text = row.get(c.get("caption_column") or "text")
            if name and isinstance(text, str):
                annotations[name] = text

    @torch.no_grad()
    def encode(file, dimensions):
        drop = bool(c.get("cfg_dropout")) and rng.random() < c["cfg_dropout"]
        variant = rng.randrange(max(1, c.get("cache_variants", 1))) if c.get("cache_latents") else 0
        key = (file, variant, drop)
        if key in cache:
            return tuple(item.to(device) if item is not None else None for item in cache[key])
        prompt = c.get("instance_prompt") or ""
        description = annotations.get(file.name, "")
        for ext in (".txt", ".caption"):
            caption = file.with_suffix(ext)
            if caption.is_file() and not caption.is_symlink() and caption.stat().st_size <= 65536:
                description = caption.read_text(encoding="utf-8")
                break
        prompt = "" if drop else (prompt + " " + description).strip()
        center = (0.5, 0.5) if c.get("center_crop") else (rng.random(), rng.random())
        x = read_pixels(file, dimensions, center, c.get("random_flip") and rng.random() < 0.5, frames)
        z = normalize_latents(pipe, family, pipe.vae.encode(x[None].to(device)).latent_dist.sample())
        result = (z.to(dtype), *conditioning(pipe, family, prompt, device))
        if c.get("cache_latents"):
            cache[key] = tuple(item.cpu() if item is not None else None for item in result)
        return result

    def unet_loss(data, dimensions):
        width, height = dimensions
        z = torch.cat([d[0] for d in data])
        text = torch.cat([d[1] for d in data])
        additional = {}
        if xl:
            additional["added_cond_kwargs"] = {
                "text_embeds": torch.cat([d[2] for d in data]),
                "time_ids": torch.tensor(
                    [[height, width, 0, 0, height, width]] * len(data), device=device, dtype=dtype
                ),
            }
        noise = torch.randn_like(z)
        times = torch.randint(0, noise_scheduler.config.num_train_timesteps, (len(data),), device=device)
        noisy = noise_scheduler.add_noise(z, noise, times)
        velocity = noise_scheduler.config.prediction_type == "v_prediction"
        target = noise_scheduler.get_velocity(z, noise, times) if velocity else noise
        prediction = pipe.unet(noisy, times, text, **additional).sample
        loss = F.mse_loss(prediction.float(), target.float(), reduction="none").mean((1, 2, 3))
        if c.get("snr_gamma"):
            snr = compute_snr(noise_scheduler, times)
            loss *= snr.clamp(max=c["snr_gamma"]) / (snr + int(velocity)).clamp_min(1e-8)
        return loss.mean()

    emit("phase", phase="training", message="正在训练扩散 LoRA")
    checkpoints = []
    stopped = False
    for step in range(start + 1, steps + 1):
        torch.manual_seed(seed + step)
        rng.seed(seed + step)
        network.train()
        opt.zero_grad(set_to_none=True)
        avg = 0
        epoch, offset = divmod(step - 1, epoch_steps)
        if step == start + 1 or offset == 0:
            epoch_batches = batches(epoch)
        current = epoch_batches[offset * accumulation : (offset + 1) * accumulation]
        count = sum(len(items) for _, items in current)
        for dimensions, items in current:
            data = [encode(file, dimensions) for file in items]
            loss = (flow_loss(c, pipe, data) if flow else unet_loss(data, dimensions)) * len(items) / count
            if not torch.isfinite(loss):
                raise ValueError("损失非有限值")
            loss.backward()
            avg += loss.item()
        norm = torch.nn.utils.clip_grad_norm_(params, c.get("max_grad_norm") or 1.0)
        opt.step()
        for ema, param in zip(moving, params):
            ema.lerp_(param.detach(), 1 - decay)
        schedule.step()
        emit(
            "progress",
            step=step,
            total_steps=steps,
            loss=avg,
            grad_norm=float(norm),
            epoch=step / epoch_steps,
            learning_rate=schedule.get_last_lr()[0],
        )
        stopped = (out / ".stop").exists()
        if stopped or step == steps or c.get("save_steps") and step % c["save_steps"] == 0:
            checkpoint = out / f"checkpoint-{step}"
            temp = out / f".saving-{step}"
            save(temp)
            torch.save(
                dict(optimizer=opt.state_dict(), scheduler=schedule.state_dict(), ema=moving),
                temp / "optimizer.pt",
            )
            (temp / "bq_state.json").write_text(json.dumps({"step": step, "model": c["base_model"]}))
            temp.rename(checkpoint)
            checkpoints.append(checkpoint)
            emit("checkpoint", step=step)
            if c.get("save_total_limit") and len(checkpoints) > c["save_total_limit"]:
                shutil.rmtree(checkpoints.pop(0))
        if stopped:
            break
        if not frames and c.get("sample_every") and step % c["sample_every"] == 0:
            network.eval()
            for i, prompt in enumerate(c.get("sample_prompts", [])[:4]):
                name = f"sample-{step}-{i}.png"
                pipe.vae.to(dtype=dtype)
                sample = pipe(
                    prompt,
                    height=size,
                    width=size,
                    num_inference_steps=20,
                    generator=torch.Generator(device=device).manual_seed(seed),
                ).images[0]
                pipe.vae.to(dtype=torch.float32)
                sample.save(out / name)
                emit("sample", step=step, path=name, prompt=prompt, seed=seed)
    for ema, param in zip(moving, params):
        param.data.copy_(ema)
    save(out)
    return dict(lora_path=str(out / "pytorch_lora_weights.safetensors"), stopped=stopped)
