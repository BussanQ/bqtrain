"""Conditioning and flow objectives for packed image and joint video transformers."""

import torch
import torch.nn.functional as F

FLUX2 = {"flux.2-klein", "flux.2-dev"}
QWEN = {"qwen-image", "qwen-image-2.1"}
LTX = {"ltx-2", "ltx-2.5"}
MINIMAX = {"minimax-h3", "minimax-h3-image"}
MODULAR = MINIMAX | {"flux.3-klein-base"}
WAN = {"wan", "wan2.2-ti2v-5b"}


def move(tree, device):
    if torch.is_tensor(tree):
        return tree.detach().to(device)
    if isinstance(tree, dict):
        return {k: move(v, device) for k, v in tree.items()}
    if isinstance(tree, (tuple, list)):
        return type(tree)(move(v, device) for v in tree)
    return tree


def model_pixels(family, x):
    if family in QWEN or family == "krea-2":
        x = x.unsqueeze(2)
    if family in MINIMAX:
        shape = (1, 3) + (1,) * (x.ndim - 2)
        mean = x.new_tensor([0.485, 0.456, 0.406]).view(shape)
        std = x.new_tensor([0.229, 0.224, 0.225]).view(shape)
        return ((x + 1) * 0.5 - mean) / std
    return x


def normalized(pipe, family, z):
    vae = pipe.vae
    config = vae.config
    if family in FLUX2 or family in ("flux.3-klein-base", "moss-image"):
        # BN runs on the 2x2 unshuffled channels, before flattening spatial axes.
        z = F.pixel_unshuffle(z, 2)
        mean = vae.bn.running_mean.view(1, -1, 1, 1)
        std = (vae.bn.running_var + config.batch_norm_eps).sqrt().view(1, -1, 1, 1)
        return (z - mean) / std
    if family in WAN | QWEN | MINIMAX or family == "krea-2":
        dims = (1, -1) + (1,) * (z.ndim - 2)
        return (z - z.new_tensor(config.latents_mean).view(dims)) / z.new_tensor(config.latents_std).view(dims)
    if family in LTX:
        return pipe._normalize_latents(z, vae.latents_mean, vae.latents_std, config.scaling_factor)
    return (z - (getattr(config, "shift_factor", None) or 0)) * config.scaling_factor


def packed(pipe, family, z):
    if family in FLUX2 or family == "flux.3-klein-base":
        return z.flatten(2).transpose(1, 2)
    if family in QWEN or family == "krea-2":
        b, c, _, h, w = z.shape
        return pipe._pack_latents(z, b, c, h, w)
    if family in LTX:
        return pipe._pack_latents(z, pipe.transformer_spatial_patch_size, pipe.transformer_temporal_patch_size)
    if family in MINIMAX:
        from diffusers.modular_pipelines.minimax_h3.before_denoise import patchify_video_latents

        if z.ndim == 4:
            z = z.unsqueeze(2)
        return patchify_video_latents(z, pipe.patch_size).unsqueeze(0)
    return z


def prepare_joint(pipe, family, prompt, size, frames):
    """Let Diffusers plan multimodal tokens, RoPE positions and attention masks.

    Stop before the first denoising computation. We never reuse an inference
    activation for gradient computation, or let scheduler updates enter loss.
    """

    class Ready(Exception):
        pass

    context = {}

    def capture(module, args, kwargs):
        if args:
            raise ValueError("此版本的多模态管线没有提供命名输入")
        context.update(kwargs)
        raise Ready

    width, height = size
    kw = dict(prompt=prompt, height=height, width=width)
    if family == "minimax-h3-image":
        kw["min_generation_area"] = 1024
    else:
        kw["num_inference_steps"] = 4
    if frames:
        kw["num_frames"] = frames
    if family in LTX:
        kw.update(guidance_scale=1.0, stg_scale=0.0, modality_scale=1.0)
        import inspect

        kw = {k: v for k, v in kw.items() if k in inspect.signature(pipe.__call__).parameters}
    hook = pipe.transformer.register_forward_pre_hook(capture, with_kwargs=True)
    try:
        pipe(**kw)
    except Ready:
        pass
    finally:
        hook.remove()
    if not context:
        raise ValueError("管线未生成多模态条件，请核对计算库版本")
    shape = context.pop("hidden_states").shape
    context.pop("timestep", None)
    context.pop("sigma", None)
    if family in LTX:
        # Train only the visual stream. The model's audio tokens remain
        # disconnected, as the input dataset contains no supervised audio.
        context.update(isolate_modalities=True)
    return shape, context


def prepare_flow(pipe, family, prompt, device, z, size, frames, dtype):
    code = packed(pipe, family, z)
    context = {"return_dict": False}
    if family in MODULAR | LTX:
        shape, context = prepare_joint(pipe, family, prompt, size, frames)
        if tuple(shape) != tuple(code.shape):
            raise ValueError(f"素材编码维度 {tuple(code.shape)} 与管线要求 {tuple(shape)} 不一致")
    elif family in FLUX2:
        text, ids = pipe.encode_prompt(prompt=prompt, device=device)
        context.update(
            encoder_hidden_states=text,
            img_ids=pipe._prepare_latent_ids(z),
            txt_ids=ids,
            guidance=torch.ones(1, device=device, dtype=dtype) if family == "flux.2-dev" else None,
        )
    elif family in QWEN or family == "krea-2":
        text, mask, *extra = pipe.encode_prompt(prompt=prompt, device=device)
        h, w = z.shape[-2:]
        context.update(encoder_hidden_states=text)
        if family == "krea-2":
            context.update(
                encoder_attention_mask=mask,
                position_ids=pipe.prepare_position_ids(
                    text.shape[1], h // pipe.patch_size, w // pipe.patch_size, device
                ),
            )
        else:
            context["encoder_hidden_states_mask"] = mask
            if family == "qwen-image-2.1":
                pad = extra[0]
                context.update(
                    img_shapes=[[(1, h, w)]],
                    img_mask=torch.cat([pad, pad.new_ones((1, code.shape[1] // 4))], 1),
                )
            else:
                context.update(
                    img_shapes=[[(1, h // 2, w // 2)]],
                    guidance=torch.ones(1, device=device, dtype=dtype)
                    if getattr(pipe.transformer.config, "guidance_embeds", False)
                    else None,
                )
    elif family == "z-image":
        context["cap_feats"] = pipe.encode_prompt(
            prompt=prompt, device=device, do_classifier_free_guidance=False
        )[0]
    elif family == "moss-image":
        text, mask = pipe.encode_prompt(prompt)
        context.update(encoder_hidden_states=text, encoder_attention_mask=mask)
    else:
        raise ValueError("扩散训练管线不匹配")
    return code.to(dtype), context


def shifted_sigma(c, pipe, z):
    count = z.shape[0]
    t = torch.rand(count, device=z.device)
    shift = c.get("flow_shift")
    if shift == "auto":
        length = z.shape[1] if z.ndim == 3 else z.shape[-1] * z.shape[-2] / 4
        shift = max(0.5, min(12, (length / 256) ** 0.5))
    elif not isinstance(shift, (int, float)):
        shift = getattr(pipe.scheduler.config, "shift", 1.0) or 1.0
    return shift * t / (1 + (shift - 1) * t)


def advanced_loss(c, pipe, sample):
    family = c["model_family"]
    code, context = sample
    inputs = dict(context)
    sigma = shifted_sigma(c, pipe, code)
    if family == "minimax-h3-image":
        # A different output head is used for each step of the fixed grid.
        grid = pipe.scheduler.sigmas[:-1]
        i = int(torch.randint(len(grid), (1,)).item())
        inputs["pdd_step_index"] = i
        sigma = grid[i : i + 1].to(code.device)
    noise = torch.randn_like(code)
    scale = sigma.reshape((1,) * code.ndim).to(code.dtype)
    noisy = code.lerp(noise, scale)
    target = noise - code
    if family == "z-image":
        inputs.update(x=list(noisy.unsqueeze(2).unbind(0)), t=1 - sigma)
        prediction = pipe.transformer(**inputs)[0]
        prediction = -torch.stack(list(prediction)).squeeze(2)
    else:
        inputs.update(hidden_states=noisy, timestep=sigma)
        if family in MINIMAX:
            inputs.update(timestep=1 - sigma, timestep_indices=torch.zeros_like(inputs["timestep_indices"]))
            target = -target
        if family in LTX or family == "moss-image":
            inputs["timestep"] = sigma * pipe.scheduler.config.num_train_timesteps
        if family in LTX:
            inputs["sigma"] = inputs["timestep"]
        prediction = pipe.transformer(**inputs)[0]
        if family == "qwen-image-2.1":
            # The joint VLM stream also contains projected text positions.
            prediction = prediction[:, -code.shape[1] :]
    if prediction.shape != target.shape:
        raise ValueError(f"预测维度 {prediction.shape} 与训练目标 {target.shape} 不一致")
    loss = F.mse_loss(prediction.float(), target.float())
    return loss * (6 * sigma * (1 - sigma)).mean() if c.get("weighting_scheme") == "bell" else loss
