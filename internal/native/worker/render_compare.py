"""Measure inference alternatives inside one independent, freshly loaded pipeline."""

import time
from contextlib import contextmanager, ExitStack
from pathlib import Path


import torch


def image_batch(pipe, args, batch, together):
    device = args["generator"].device
    prompts = batch["prompts"]
    generators = [torch.Generator(device=device).manual_seed(seed) for seed in batch["seeds"]]
    if together:
        options = {**args, "prompt": prompts, "generator": generators}
        if isinstance(options.get("negative_prompt"), str):
            options["negative_prompt"] = [options["negative_prompt"]] * len(prompts)
        result = list(pipe(**options).images)
    else:
        result = [
            pipe(**{**args, "prompt": text, "generator": g}).images[0] for text, g in zip(prompts, generators)
        ]
    if len(result) != len(prompts):
        raise ValueError("本次返回的图像数量与种子数量不一致")
    return result


def combine_forward(original, negative, scale):
    def fused(*positional, **kw):
        if positional or kw.get("return_dict", True) or "encoder_hidden_states" not in kw:
            raise ValueError("当前 Wan 版本不支持合并前向调用")
        positive = kw["encoder_hidden_states"]
        kw["encoder_hidden_states"] = torch.cat((positive, negative.to(positive)))
        for key in ("hidden_states", "timestep", "encoder_hidden_states_image"):
            if kw.get(key) is not None:
                tensor = kw[key]
                kw[key] = torch.cat((tensor, tensor))
        prediction = original(**kw)[0]
        cond, uncond = prediction.chunk(2, dim=0)
        return (uncond + scale * (cond - uncond),)

    return fused


@contextmanager
def override_forward(module, fn):
    previous = vars(module).get("forward")
    module.forward = fn
    try:
        yield
    finally:
        if previous is None:
            del module.forward
        else:
            module.forward = previous


@contextmanager
def wan_guidance(pipe, args, enabled):
    if not enabled:
        yield args
        return
    options = dict(args)
    scale = options.get("guidance_scale", 5.0)
    if scale <= 1:
        raise ValueError("合并引导需要 CFG 大于 1")
    # Pre-encode both conditions, then feed guidance-combined predictions
    # directly to the pipeline's native sampler. Only this instance is wrapped.
    prompt = options.pop("prompt")
    negative = options.pop("negative_prompt", None)
    embed = pipe.encode_prompt(
        prompt=prompt, negative_prompt=negative, do_classifier_free_guidance=True, device=pipe._execution_device
    )
    options.update(prompt_embeds=embed[0], guidance_scale=1.0)
    second = options.pop("guidance_scale_2", None)
    if second is not None:
        options["guidance_scale_2"] = 1.0
    with ExitStack() as stack:
        for name, cfg in (("transformer", scale), ("transformer_2", scale if second is None else second)):
            model = getattr(pipe, name, None)
            if model is None:
                continue
            stack.enter_context(override_forward(model, combine_forward(model.forward, embed[1], cfg)))
        yield options


@torch.inference_mode()
def benchmark(pipe, c, args, device, emit):
    import numpy as np
    from video_io import as_image

    def synchronize():
        if device != "cpu":
            getattr(torch, device).synchronize()

    def sample(together):
        options = dict(args)
        options.pop("callback_on_step_end", None)
        options.pop("callback_on_step_end_tensor_inputs", None)
        options["generator"] = torch.Generator(device=args["generator"].device).manual_seed(c["seed"])
        if not c.get("_video"):
            return image_batch(pipe, options, c["batch"], together)
        with wan_guidance(pipe, options, together) as kwargs:
            return list(pipe(**kwargs).frames[0])

    emit("phase", phase="warming")
    # An untimed pass pays for lazy initialization. It never changes the
    # generators used by the timed methods.
    opts = dict(args)
    opts["num_inference_steps"] = 1
    opts.pop("callback_on_step_end", None)
    opts.pop("callback_on_step_end_tensor_inputs", None)
    opts["generator"] = torch.Generator(device=args["generator"].device).manual_seed(c["seed"])
    pipe(**opts)
    timings = []
    peaks = []
    images = []
    for mode in (False, True):
        synchronize()
        if device in ("cuda", "xpu"):
            getattr(torch, device).reset_peak_memory_stats()
        start = time.perf_counter()
        frames = sample(mode)
        synchronize()
        timings.append(time.perf_counter() - start)
        peaks.append(getattr(torch, device).max_memory_allocated() if device in ("cuda", "xpu") else None)
        values = []
        for item in frames:
            img = as_image(item)
            img.thumbnail((256, 256))
            values.append(np.asarray(img, dtype=np.float32))
        images.append(values)
    if len(images[0]) != len(images[1]) or not images[0]:
        raise ValueError("两轮生成结果的数量不匹配")
    delta = np.mean([np.abs(x - y).mean() for x, y in zip(*images)]) / 255
    return dict(
        baseline=timings[0],
        candidate=timings[1],
        speedup=timings[0] / timings[1],
        mean_absolute_error=float(delta),
        baseline_peak=peaks[0],
        candidate_peak=peaks[1],
        samples=len(images[0]),
    )


@torch.inference_mode()
def save_batch(pipe, c, args):
    images = image_batch(pipe, args, c["batch"], True)
    for i, image in enumerate(images):
        image.save(Path(c["output"]).parent / f"batch-{i:02d}.png", "PNG")
    return dict(count=len(images))
