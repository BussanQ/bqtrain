"""Per-job inference configuration. Never modify the persisted base weights."""

import torch


def precision(name, device):
    if name in (None, "off", "none", "auto"):
        return None
    from torchao.quantization import Int8WeightOnlyConfig

    if name == "int8":
        return Int8WeightOnlyConfig()
    if device != "cuda" or torch.version.hip or torch.cuda.get_device_capability() < (8, 9):
        raise ValueError("FP8 计算需要兼容的 NVIDIA GPU")
    if name in ("nvfp4", "mxfp8") and torch.cuda.get_device_capability()[0] < 10:
        raise ValueError("NVFP4 和 MXFP8 需要 Blackwell 或更新的显卡")
    if name == "nvfp4":
        from torchao.prototype.mx_formats.inference_workflow import NVFP4WeightOnlyConfig

        return NVFP4WeightOnlyConfig()
    if name == "mxfp8":
        from torchao.prototype.mx_formats.inference_workflow import MXDynamicActivationMXWeightConfig

        return MXDynamicActivationMXWeightConfig()
    if name == "fp8_dynamic":
        from torchao.quantization import Float8DynamicActivationFloat8WeightConfig

        return Float8DynamicActivationFloat8WeightConfig()
    if name == "fp8":
        from torchao.quantization import Float8WeightOnlyConfig

        return Float8WeightOnlyConfig()
    raise ValueError("该精度模式当前不可用")


def apply_precision(modules, config):
    if config is None:
        return
    if not modules:
        raise ValueError("模型缺少所选量化组件")
    from torchao.quantization import quantize_

    for module in modules:
        if getattr(module, "is_quantized", False):
            raise ValueError("此组件已经量化，请勿重复量化")
        quantize_(module, config)


def components(pipe, names):
    result = []
    for key in names:
        obj = getattr(pipe, key, None)
        if isinstance(obj, torch.nn.Module) and not any(obj is x for x in result):
            result.append(obj)
    return result


def tune_engine(pipe, c, device):
    networks = components(
        pipe, ("transformer", "transformer_2", "unet", "transformer_ref", "unconditional_transformer")
    )
    encoders = components(pipe, ("text_encoder", "text_encoder_2", "text_encoder_3", "text_encoder_4"))
    if c.get("loras") and c.get("lora_fuse") == "on":
        if not hasattr(pipe, "fuse_lora"):
            raise ValueError("此管线不支持合并 LoRA")
        pipe.fuse_lora(safe_fusing=True)
        if hasattr(pipe, "unload_lora_weights"):
            pipe.unload_lora_weights()
    apply_precision(networks, precision(c.get("transformer_quant"), device))
    apply_precision(encoders, precision(c.get("text_encoder_quant"), device))
    backend = c.get("attention_backend", "auto")
    if backend != "auto":
        choice = {
            "sdpa": "native",
            "cudnn": "_native_cudnn",
            "flash_sdpa": "_native_flash",
            "flash2": "flash",
            "flash3": "_flash_3",
        }.get(backend, backend)
        if not networks:
            raise ValueError("找不到支持选择注意力后端的组件")
        for module in networks:
            if backend == "xformers" and hasattr(module, "enable_xformers_memory_efficient_attention"):
                module.enable_xformers_memory_efficient_attention()
            elif hasattr(module, "set_attention_backend"):
                module.set_attention_backend(choice)
            else:
                raise ValueError("当前网络不支持切换注意力后端")
    if c.get("memory_mode") in {"low_vram", "balanced"}:
        for module in components(pipe, ("vae", "audio_vae")):
            if hasattr(module, "enable_tiling"):
                module.enable_tiling()
            if hasattr(module, "enable_slicing"):
                module.enable_slicing()
    cache = c.get("transformer_cache", "off")
    if cache != "off":
        from diffusers.hooks import FirstBlockCacheConfig, TextKVCacheConfig

        for module in networks:
            if not hasattr(module, "enable_cache"):
                raise ValueError("当前模型不支持 Transformer 缓存")
            config = (
                TextKVCacheConfig()
                if cache == "static"
                else FirstBlockCacheConfig(threshold=c.get("transformer_cache_threshold", 0.05))
            )
            module.enable_cache(config)
    speed = c.get("speed_mode") or ("eager" if c.get("memory_mode") == "fast" else "off")
    if speed != "off":
        if device == "cuda":
            torch.set_float32_matmul_precision("high")
            torch.backends.cudnn.benchmark = True
        unet = getattr(pipe, "unet", None)
        if isinstance(unet, torch.nn.Module):
            unet.to(memory_format=torch.channels_last)
    if speed in {"default", "max"}:
        if device == "mps":
            raise ValueError("此版本的编译选项需要 CPU 或兼容的独立 GPU，请改用即时执行")
        for module in networks:
            mode = "max-autotune-no-cudagraphs" if speed == "max" else "default"
            if hasattr(module, "compile_repeated_blocks") and getattr(module, "_repeated_blocks", None):
                module.compile_repeated_blocks(mode=mode)
            elif hasattr(module, "compile"):
                module.compile(mode=mode)
            else:
                raise ValueError("当前版本不支持编译此组件")
