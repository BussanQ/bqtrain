"""Load independent Diffusers components for training and local rendering."""

import inspect
from pathlib import Path

import torch
from flow_models import MODULAR, WAN


def load_moss(c, dtype):
    import importlib.util
    import sys

    from diffusers import AutoencoderKLFlux2
    from transformers import AutoModel, AutoTokenizer

    if not c.get("_reviewed"):
        raise ValueError("运行 MOSS 之前需要授权自定义管线")
    root = Path(c["model_local_path"])
    source = root / "pipeline_moss_image.py"
    # Only staged code approved and re-hashed for this exact job by review.py.
    spec = importlib.util.spec_from_file_location("pipeline_moss_image", source)
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    options = dict(use_safetensors=True, local_files_only=True)
    return module.MOSSImagePipeline(
        transformer=module.MOSSImageTransformer.from_pretrained(
            root / "transformer", torch_dtype=dtype, **options
        ),
        scheduler=module.MOSSImageScheduler.from_pretrained(root / "scheduler", local_files_only=True),
        text_encoder=AutoModel.from_pretrained(root / "text_encoder", dtype=dtype, **options),
        tokenizer=AutoTokenizer.from_pretrained(root / "tokenizer", local_files_only=True),
        vae=AutoencoderKLFlux2.from_pretrained(root / "vae", torch_dtype=torch.float32, **options),
    )


def check_component_sources(pipe, base):
    root = Path(base)
    if not root.is_absolute():
        return
    root = root.resolve(strict=True)
    for field in pipe.component_names:
        spec = pipe.get_component_spec(field)
        if spec.default_creation_method != "from_pretrained":
            continue
        src = spec.pretrained_model_name_or_path
        if not src or not Path(src).is_absolute() or Path(src).resolve() != root:
            raise ValueError("本地快照缺少管线组件 " + field + "，请先下载完整分区")
        folder = (root / (spec.subfolder or "")).resolve()
        if not folder.is_relative_to(root) or not folder.is_dir():
            raise ValueError("管线组件目录无效：" + field)


def load_pipeline(c, dtype, device):
    import diffusers

    family = c["model_family"]
    base = c["base_model"]
    parallel = len(c.get("gpu_ids") or []) > 1 and c.get("_render")
    quant = c.get("base_precision") in ("nf4", "int8")
    if quant:
        from diffusers import BitsAndBytesConfig

        four = c["base_precision"] == "nf4"
        bnb = BitsAndBytesConfig(
            load_in_4bit=four,
            load_in_8bit=not four,
            bnb_4bit_compute_dtype=dtype,
            bnb_4bit_quant_type="nf4",
            bnb_4bit_use_double_quant=True,
        )
    if family == "moss-image":
        pipe = load_moss(c, dtype)
    elif family in MODULAR:
        args = dict(trust_remote_code=False)
        if family == "minimax-h3":
            args["workflow"] = (
                "ref2va"
                if c.get("h3_task") == "ref2va"
                else "fl2va"
                if c.get("first_frame") or c.get("last_frame")
                else "t2va"
            )
        pipe = diffusers.ModularPipeline.from_pretrained(base, **args)
        if type(pipe).__name__ != c["_pipeline"] and not (
            family == "flux.3-klein-base" and type(pipe).__name__ == "Flux3DistilledModularPipeline"
        ):
            raise ValueError("请选择与模型系列对应的模块化管线")
        check_component_sources(pipe, base)
        if quant:
            pipe.load_components(
                names=["transformer_ref" if c.get("h3_task") == "ref2va" else "transformer"],
                dtype=dtype,
                quantization_config=bnb,
            )
        pipe.load_components(dtype=dtype)
    else:
        cls = getattr(diffusers, c["_pipeline"], None)
        if not cls:
            raise ValueError("请更新 Diffusers 以加载 " + c["_pipeline"])
        options = dict(torch_dtype=dtype, use_safetensors=True, trust_remote_code=False)
        if parallel:
            options["device_map"] = "balanced"
        if family.startswith("cosmos3-"):
            options["enable_safety_checker"] = True
        if family == "hidream" and c.get("text_encoder_path"):
            from transformers import AutoTokenizer, LlamaForCausalLM

            folder = c["text_encoder_path"]
            options["text_encoder_4"] = LlamaForCausalLM.from_pretrained(
                folder, dtype=dtype, local_files_only=True, use_safetensors=True
            )
            options["tokenizer_4"] = AutoTokenizer.from_pretrained(folder, local_files_only=True)
        if quant:
            from diffusers.quantizers import PipelineQuantizationConfig

            name = "unet" if family in ("sdxl", "sd15") else "transformer"
            options["quantization_config"] = PipelineQuantizationConfig(quant_mapping={name: bnb})
        if str(base).lower().endswith(".safetensors"):
            if not hasattr(cls, "from_single_file"):
                raise ValueError("此系列需要完整 Diffusers 目录")
            pipe = cls.from_single_file(base, **options)
        else:
            pipe = cls.from_pretrained(base, **options)
    if family in WAN and getattr(pipe, "transformer_2", None) is not None:
        raise ValueError("请使用单个 Transformer 的 Wan 模型")
    pipe.set_progress_bar_config(disable=True)
    swap = c.get("block_swap")
    if swap and swap != "off":
        for component in pipe.components.values():
            if isinstance(component, torch.nn.Module) and component is not pipe.transformer:
                component.to(device)
    elif not parallel:
        pipe.to(device)
    return pipe


def configure_training(c, network, device):
    if c.get("gradient_checkpointing") and getattr(network, "_supports_gradient_checkpointing", False):
        network.enable_gradient_checkpointing()

    swap = c.get("block_swap")
    if swap and swap != "off":
        if not getattr(network, "is_gradient_checkpointing", False):
            raise ValueError("此管线不支持启用层交换所需的梯度检查点")
        blocks = [
            block
            for child in network.children()
            if isinstance(child, torch.nn.ModuleList)
            for block in child
            if any(True for _ in block.parameters())
        ]
        n = max(1, len(blocks) // 2) if swap == "auto" else int(swap)
        if not 0 < n <= len(blocks):
            raise ValueError(f"模型含 {len(blocks)} 个可交换层")
        # Only frozen weights move. Adapter and optimizer tensors stay on
        # their rank's device. Forward hooks also run on checkpoint replay.
        moving = set()

        def install(block):
            params = [p for p in block.parameters() if not p.requires_grad and id(p) not in moving]
            moving.update(id(p) for p in params)

            def onload(module, args):
                for p in params:
                    p.data = p.data.to(device)

            def release(module, args, result):
                for p in params:
                    p.data = p.data.cpu()

            block.register_forward_pre_hook(onload)
            block.register_forward_hook(release, always_call=True)

        for block in blocks[-n:]:
            install(block)
        for p in network.parameters():
            if id(p) not in moving:
                p.data = p.data.to(device)
        for buf in network.buffers():
            buf.data = buf.data.to(device)
    mode = c.get("compile_transformer")
    if mode == "on" or (
        mode == "auto"
        and device == "cuda"
        and not (swap and swap != "off")
        and not c.get("bucketing")
        and c.get("base_precision") == "bf16"
    ):
        if not hasattr(network, "compile"):
            raise ValueError("当前 PyTorch 版本不能编译 Transformer")
        network.compile(dynamic=True)


def inference_options(pipe, c, width, height, frames, prompt, seed, device):
    family = c["model_family"]
    args = dict(
        prompt=prompt, width=width, height=height, generator=torch.Generator(device=device).manual_seed(seed)
    )
    if frames:
        args["num_frames"] = frames
    if family != "minimax-h3-image":
        args["num_inference_steps"] = c.get("steps") or 20
    else:
        args["min_generation_area"] = 1024
    if family not in MODULAR:
        fields = inspect.signature(pipe.__call__).parameters
        if "negative_prompt" in fields and c.get("negative_prompt"):
            args["negative_prompt"] = c["negative_prompt"]
        if c.get("guidance") is not None:
            if "true_cfg_scale" in fields and family.startswith("qwen-"):
                args["true_cfg_scale"] = c["guidance"]
                args.setdefault("negative_prompt", " ")
            elif "guidance_scale" in fields:
                args["guidance_scale"] = c["guidance"]
        if "guidance_scale_2" in fields and c.get("guidance_2") is not None:
            args["guidance_scale_2"] = c["guidance_2"]
        if family.startswith("cosmos3-"):
            args["fps"] = float(c.get("fps") or 24)
            args["enable_sound"] = bool(c.get("enable_sound", family == "cosmos3-nano"))
        if "frame_rate" in fields and c.get("fps"):
            args["frame_rate"] = float(c["fps"])
    return args


@torch.no_grad()
def generate(pipe, c, args, path):
    family = c["model_family"]
    video = c.get("_video")
    audio = rate = None
    if family == "minimax-h3":
        result = pipe(output=["videos", "audio", "sampling_rate"], **args)
        frames = result["videos"][0]
        audio, rate = result["audio"], result["sampling_rate"]
    elif family in MODULAR:
        images = pipe(output="images", **args)
    else:
        result = pipe(**args)
        if family.startswith("cosmos3-"):
            frames = result.video
            audio = result.sound
            if audio is not None:
                rate = pipe.sound_tokenizer.config.sampling_rate
        elif video:
            frames = result.frames[0]
            audio = getattr(result, "audio", None)
            if audio is not None:
                cfg = pipe.vocoder.config
                rate = (
                    getattr(cfg, "output_sampling_rate", None)
                    or getattr(cfg, "sampling_rate", None)
                    or pipe.audio_sampling_rate
                )
        else:
            images = result.images
    if video:
        from video_io import write_video

        if not c.get("enable_sound", True):
            audio = None
        write_video(path, frames, int(c.get("fps") or 24), audio, rate)
    elif family == "qwen-layered":
        from PIL import Image

        layers = images[0]
        if not layers:
            raise ValueError("未生成可保存的图层")
        combined = Image.new("RGBA", layers[0].size)
        for i, layer in enumerate(layers):
            rgba = layer.convert("RGBA")
            rgba.save(Path(path).parent / f"layer-{i:02d}.png", "PNG")
            combined = Image.alpha_composite(combined, rgba)
        combined.save(path, "PNG")
    else:
        images[0].save(path, "PNG")


def attach_adapters(pipe, c):
    items = c.get("loras") or []
    if not items:
        return
    weights = [float(item.get("weight", 1)) for item in items]
    names = ["bq" + str(i) for i in range(len(items))]
    if hasattr(pipe, "load_lora_weights"):
        for name, item in zip(names, items):
            path = Path(item["id"])
            pipe.load_lora_weights(
                str(path.parent),
                weight_name=path.name,
                adapter_name=name,
                local_files_only=True,
                use_safetensors=True,
            )
        if hasattr(pipe, "set_adapters"):
            pipe.set_adapters(names, adapter_weights=weights)
        elif len(names) > 1 or weights != [1.0]:
            raise ValueError("当前管线只支持单个原始强度的适配器")
        return
    from peft import LoraConfig, inject_adapter_in_model, set_peft_model_state_dict
    from safetensors.torch import load_file

    # For transformer classes without a LoRA loader, inject the PEFT
    # projection names and ranks recorded in the local adapter itself.
    network = pipe.transformer
    for name, item, weight in zip(names, items, weights):
        params = {
            k.removeprefix("transformer."): t
            for k, t in load_file(item["id"]).items()
            if k.startswith("transformer.")
        }
        rank = {
            k.removesuffix(".lora_A.weight"): t.shape[0]
            for k, t in params.items()
            if k.endswith(".lora_A.weight")
        }
        if not rank:
            raise ValueError("适配器不含可识别的 Transformer LoRA 层")
        r = next(iter(rank.values()))
        cfg = LoraConfig(r=r, lora_alpha=r, rank_pattern=rank, target_modules=list(rank))
        inject_adapter_in_model(cfg, network, adapter_name=name)
        result = set_peft_model_state_dict(network, params, adapter_name=name)
        if result.unexpected_keys or any("lora_" in k and ("." + name + ".") in k for k in result.missing_keys):
            raise ValueError("LoRA 与当前基座不匹配")
    from peft.tuners.lora import LoraLayer

    for module in network.modules():
        if isinstance(module, LoraLayer):
            module.set_adapter(names)
            for name, weight in zip(names, weights):
                if name in module.scaling:
                    module.set_scale(name, weight)


def prepare_inputs(pipe, c, args):
    import diffusers
    from PIL import Image

    def read(path):
        with Image.open(path) as src:
            return src.convert("RGB")

    family = c["model_family"]
    refs = [read(path) for path in c.get("reference_images", [])]
    first = c.get("first_frame")
    last = c.get("last_frame")
    if c.get("_video"):
        if c.get("continuation_video"):
            from video_io import continuation

            args["video"] = continuation(c)
            args["condition_video_keep"] = "first"
            args["condition_frame_indexes_vision"] = [0, 1]
        if family == "minimax-h3" and c.get("h3_task") == "ref2va":
            from video_io import h3_references

            args["references"] = h3_references(c, refs, pipe.audio_sampling_rate)
            if c.get("reference_image_size") != "max":
                pipe.register_to_config(reference_image_short_edge=min(c["width"], c["height"]))
        elif first or last:
            if family == "wan2.2-ti2v-5b":
                pipe = diffusers.WanImageToVideoPipeline.from_pipe(pipe)
            elif family in ("ltx-2", "ltx-2.5"):
                pipe = diffusers.LTX2ImageToVideoPipeline.from_pipe(pipe)
            if first:
                args["image"] = read(first)
            if last:
                args["last_image"] = read(last)
        return pipe
    if c.get("image"):
        refs.insert(0, read(c["image"]))
    if family in {"qwen-layered", "qwen-edit", "qwen-edit-plus", "flux-kontext"}:
        if not refs or len(refs) > 1 and family != "qwen-edit-plus":
            raise ValueError("该编辑管线需要对应数量的原图")
        if c.get("mask_image"):
            raise ValueError("该编辑模型不支持直接使用蒙版")
        args["image"] = refs if family == "qwen-edit-plus" else refs[0]
        if family == "qwen-layered":
            args.update(layers=c.get("layers", 4), resolution=max(c["width"], c["height"]))
        return pipe
    if refs:
        if family == "qwen-image-2.1" and c.get("reference_resolution"):
            args["output_resolution"] = c["reference_resolution"]
        if c.get("mask_image") or family in {"sd15", "sdxl", "sd3", "flux", "z-image", "qwen-image"}:
            if len(refs) != 1:
                raise ValueError("此管线的重绘模式需要一张原图")
            cls = diffusers.AutoPipelineForImage2Image
            if c.get("mask_image"):
                cls = diffusers.AutoPipelineForInpainting
                from PIL import ImageFilter

                matte = read(c["mask_image"]).convert("L")
                if c.get("mask_blur"):
                    matte = matte.filter(ImageFilter.GaussianBlur(c["mask_blur"]))
                args["mask_image"] = matte
            pipe = cls.from_pipe(pipe)
            args["image"] = refs[0].resize((c["width"], c["height"]), Image.Resampling.LANCZOS)
            if args.get("mask_image") is not None:
                args["mask_image"] = args["mask_image"].resize(args["image"].size, Image.Resampling.BILINEAR)
            steps = args.get("num_inference_steps") or 20
            args["strength"] = max(c["strength"], 1 / steps)
        elif family in MODULAR:
            if family == "minimax-h3":
                raise ValueError("当前 MiniMax H3 文生视频管线只能通过首尾帧引导")
            args["image"] = refs
        elif "image" in inspect.signature(pipe.__call__).parameters:
            args["image"] = refs
        else:
            raise ValueError("此管线不支持图像参考输入")
    return pipe


def render(c, backend, emit):
    device = (
        "cuda"
        if backend in ("cuda", "rocm")
        else "xpu"
        if backend == "xpu"
        else "mps"
        if backend == "mlx" and torch.backends.mps.is_available()
        else "cpu"
    )
    if device == "cpu" and c.get("_video") and not c.get("_allow_cpu_video"):
        raise ValueError("CPU 视频生成已关闭，请在开发者模式确认资源风险后开启")
    dtype = (
        torch.float32
        if device == "cpu"
        else torch.float16
        if device == "mps" or device == "cuda" and not torch.cuda.is_bf16_supported()
        else torch.bfloat16
    )
    emit("phase", phase="loading_model")
    offload = device == "cuda" and c.get("memory_mode") in ("balanced", "low_vram")
    c["_render"] = True
    pipe = load_pipeline(c, dtype, "cpu" if offload else device)
    from render_prompt import apply_weights, load_vectors

    load_vectors(pipe, c)
    attach_adapters(pipe, c)
    args = inference_options(
        pipe,
        c,
        c["width"],
        c["height"],
        c.get("num_frames"),
        c["prompt"],
        c["seed"],
        "cpu" if device == "mps" else device,
    )
    from render_options import apply_generation_options, attach_control, latent_preview

    pipe = prepare_inputs(pipe, c, args)
    if c.get("controlnet"):
        pipe = attach_control(pipe, c, args)
    apply_generation_options(pipe, c, args)
    from render_accelerate import tune_engine

    tune_engine(pipe, c, device)
    if offload:
        if c["memory_mode"] == "low_vram":
            pipe.enable_sequential_cpu_offload()
        else:
            pipe.enable_model_cpu_offload()
    apply_weights(pipe, c, args)
    if c["model_family"] not in MODULAR:
        fields = inspect.signature(pipe.__call__).parameters
        args = {k: v for k, v in args.items() if k in fields}
        if "callback_on_step_end" in fields:
            import time

            latest = 0

            def step_end(model, step, timestep, kwargs):
                nonlocal latest
                total = max(
                    getattr(model, "num_timesteps", None) or args.get("num_inference_steps", 20), step + 1
                )
                info = dict(step=step + 1, total_steps=total, fraction=(step + 1) / total)
                if c.get("live_preview") and time.monotonic() - latest > 0.7 and step + 1 < total:
                    frame = latent_preview(kwargs.get("latents"))
                    if frame:
                        info["preview"] = frame
                        info["preview_seq"] = step + 1
                        latest = time.monotonic()
                cutoff = c.get("cfg_interval_end", 1)
                if (step + 1) / total >= cutoff and cutoff < 1 and model.do_classifier_free_guidance:
                    model._guidance_scale = 1.0
                    for key in ("prompt_embeds", "add_text_embeds", "add_time_ids"):
                        if key in kwargs:
                            kwargs[key] = kwargs[key].chunk(2)[-1]
                emit("progress", **info)
                return kwargs

            args["callback_on_step_end"] = step_end
    emit("phase", phase="generating")
    from render_compare import benchmark, save_batch, wan_guidance

    if c.get("benchmark"):
        return benchmark(pipe, c, args, device, emit)
    if c.get("batch"):
        return save_batch(pipe, c, args)
    with torch.no_grad(), wan_guidance(pipe, args, c.get("fused_guidance")) as kwargs:
        generate(pipe, c, kwargs, c["output"])
    if c.get("_video"):
        from video_io import probe

        return probe(c["output"])
    return dict(ready=True)
