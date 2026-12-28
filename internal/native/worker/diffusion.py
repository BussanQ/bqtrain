"""One local Diffusers LoRA computation, with no HTTP or job scheduler."""

import json
import math
import random
import shutil
from pathlib import Path


def train(c, backend, emit):
    from finetune import run_ranks

    return run_ranks(c, backend, emit, fit)


def fit(c, backend, emit):
    import torch.distributed as dist
    import torch
    import torch.nn.functional as F
    from diffusers import (
        DDPMScheduler,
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
        read_pixels,
    )
    from flow_models import WAN, advanced_loss, move, model_pixels, normalized, prepare_flow
    from picture import load_pipeline, configure_training, inference_options, generate
    from peft import LoraConfig, get_peft_model_state_dict, set_peft_model_state_dict, inject_adapter_in_model
    from safetensors.torch import load_file

    folder, out = Path(c["data_dir"]), Path(c["output_dir"])
    family = c["model_family"]
    flow = family not in ("sdxl", "sd15")
    advanced = flow and family not in WAN | {"sd3", "flux"}
    frames = c.get("num_frames", 17) if c.get("_video") else 0
    world = int(c.get("world_size", 1))
    local = dist.get_rank() if world > 1 else 0
    primary = local == 0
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
        dimensions = bucket_size(file, size, frames, c["_multiple"]) if c.get("bucketing") else (size, size)
        groups.setdefault(dimensions, []).append(file)

    def batches(epoch):
        # Every sample appears once per epoch. No cross-bucket padding or
        # duplicate draws for incomplete batches at the end of a group.
        order = random.Random(seed + epoch)
        result = []
        for dimensions, group in groups.items():
            shuffled = group.copy()
            order.shuffle(shuffled)
            result.extend(
                (dimensions, shuffled[i : i + batch * world]) for i in range(0, len(group), batch * world)
            )
        order.shuffle(result)
        return result

    epoch_steps = math.ceil(
        sum(math.ceil(len(group) / (batch * world)) for group in groups.values()) / accumulation
    )
    steps = c["num_epochs"] * epoch_steps if c.get("num_epochs") else c.get("train_steps", 500)
    device = "xpu" if backend == "xpu" else "cuda" if backend in ("cuda", "rocm") else "cpu"
    dtype = torch.float32
    if device != "cpu":
        dtype = {"bf16": torch.bfloat16, "fp16": torch.float16}.get(c.get("mixed_precision"), dtype)
    xl = c["model_family"] == "sdxl"
    emit("phase", phase="loading_model", message="正在加载扩散基座")
    if device == "cuda":
        torch.backends.cuda.matmul.allow_tf32 = bool(c.get("enable_tf32"))
    pipe = load_pipeline(c, dtype, device)
    cls = type(pipe)
    network = pipe.transformer if flow else pipe.unet
    pipe.vae.to(dtype=torch.float32)
    for component in pipe.components.values():
        if isinstance(component, torch.nn.Module):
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
    if hasattr(network, "add_adapter"):
        network.add_adapter(adapter)
    else:
        inject_adapter_in_model(adapter, network)
    configure_training(c, network, device)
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
        if (
            state.get("family", family) != family
            or state.get("model") != c["base_model"]
            or state.get("alpha", c.get("lora_alpha") or rank) != (c.get("lora_alpha") or rank)
        ):
            raise ValueError("检查点的模型、系列或 LoRA 缩放与本次训练不符")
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

    def save(dest, final=False):
        weights = get_peft_model_state_dict(network)
        # A raw Diffusers adapter uses scale 1. Fold alpha/r into the B
        # projection only for deployment. Training checkpoints retain the
        # unscaled factors so their optimizer moments stay valid.
        scale = (c.get("lora_alpha") or rank) / rank
        if final and scale != 1:
            weights = {k: v * scale if k.endswith(".lora_B.weight") else v for k, v in weights.items()}
        if flow:
            from safetensors.torch import save_file

            dest.mkdir(exist_ok=True)
            save_file(
                {"transformer." + k: v.detach().contiguous() for k, v in weights.items()},
                str(dest / "pytorch_lora_weights.safetensors"),
                metadata={"format": "pt"},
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
            return move(cache[key], device)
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
        pixels = model_pixels(family, x[None].to(device))
        z = normalized(pipe, family, pipe.vae.encode(pixels, return_dict=False)[0].sample())
        if advanced:
            result = prepare_flow(pipe, family, prompt, device, z, dimensions, frames, dtype)
        else:
            result = (z.to(dtype), *conditioning(pipe, family, prompt, device))
        if c.get("cache_latents"):
            cache[key] = move(result, "cpu")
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
        torch.manual_seed(seed + step + local * 1000003)
        rng.seed(seed + step + local * 1000003)
        network.train()
        opt.zero_grad(set_to_none=True)
        avg = 0
        epoch, offset = divmod(step - 1, epoch_steps)
        if step == start + 1 or offset == 0:
            epoch_batches = batches(epoch)
        current = epoch_batches[offset * accumulation : (offset + 1) * accumulation]
        count = sum(len(items) for _, items in current)
        for dimensions, items in current:
            # Split each global batch, including a short final batch. All
            # ranks contribute to the same sample-weighted gradient sum.
            items = items[local::world]
            if not items:
                continue
            if advanced:
                parts = ([file] for file in items)
            else:
                parts = [items]
            for part in parts:
                data = [encode(file, dimensions) for file in part]
                if advanced:
                    raw = advanced_loss(c, pipe, data[0])
                elif flow:
                    raw = flow_loss(c, pipe, data)
                else:
                    raw = unet_loss(data, dimensions)
                loss = raw * len(part) / count
                if not torch.isfinite(loss):
                    raise ValueError("损失非有限值")
                loss.backward()
                avg += loss.item()
        if world > 1:
            # A rank can have zero samples at the end of a bucket. Do not
            # omit a collective on such ranks or create optimizer state for
            # modules that were unused everywhere.
            active = torch.tensor([p.grad is not None for p in params], device=device, dtype=torch.int32)
            dist.all_reduce(active)
            for p, used in zip(params, active.tolist()):
                if used:
                    if p.grad is None:
                        p.grad = torch.zeros_like(p)
                    dist.all_reduce(p.grad)
            total = torch.tensor(avg, device=device, dtype=torch.float32)
            dist.all_reduce(total)
            avg = float(total)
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
        if world > 1:
            flag = torch.tensor(int(stopped), device=device)
            dist.broadcast(flag, src=0)
            stopped = bool(flag.item())
        if primary and (stopped or step == steps or c.get("save_steps") and step % c["save_steps"] == 0):
            checkpoint = out / f"checkpoint-{step}"
            temp = out / f".saving-{step}"
            save(temp)
            torch.save(
                dict(optimizer=opt.state_dict(), scheduler=schedule.state_dict(), ema=moving),
                temp / "optimizer.pt",
            )
            (temp / "bq_state.json").write_text(
                json.dumps(
                    {
                        "step": step,
                        "model": c["base_model"],
                        "family": family,
                        "alpha": c.get("lora_alpha") or rank,
                    }
                )
            )
            temp.rename(checkpoint)
            checkpoints.append(checkpoint)
            emit("checkpoint", step=step)
            if c.get("save_total_limit") and len(checkpoints) > c["save_total_limit"]:
                shutil.rmtree(checkpoints.pop(0))
        if stopped:
            break
        if primary and c.get("sample_every") and step % c["sample_every"] == 0:
            network.eval()
            for i, prompt in enumerate(c.get("sample_prompts", [])[:4]):
                name = f"sample-{step}-{i}." + ("mp4" if frames else "png")
                pipe.vae.to(dtype=dtype)
                args = inference_options(pipe, c, size, size, frames, prompt, seed, device)
                generate(pipe, c, args, out / name)
                pipe.vae.to(dtype=torch.float32)
                emit("sample", step=step, path=name, prompt=prompt, seed=seed)
        if world > 1:
            dist.barrier()
    if not primary:
        return dict(stopped=stopped)
    for ema, param in zip(moving, params):
        param.data.copy_(ema)
    save(out, final=True)
    return dict(lora_path=str(out / "pytorch_lora_weights.safetensors"), stopped=stopped)
