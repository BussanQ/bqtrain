"""Convert one requested format in a private directory supplied by Go."""

import json
import shutil
import subprocess
import sys
from pathlib import Path

TOKENIZER_FILES = (
    "tokenizer.json",
    "tokenizer.model",
    "tokenizer_config.json",
    "special_tokens_map.json",
    "chat_template.jinja",
    "vocab.json",
    "merges.txt",
    "added_tokens.json",
    "sentencepiece.bpe.model",
    "spiece.model",
    "vocab.txt",
    "processor_config.json",
    "preprocessor_config.json",
    "video_preprocessor_config.json",
    "image_processor_config.json",
)
ADAPTER_FILES = ("adapter_config.json", "adapters.safetensors", "adapter_model.safetensors")


def copy_asset(source, dest, name):
    src = source / name
    if not src.is_file() or src.stat().st_size == 0:
        raise ValueError(f"缺少文件 {name}")
    shutil.copyfile(src, dest / name)


def peft_from_mlx(source, dest, adapter):
    from safetensors.torch import load_file, save_file

    weights = load_file(str(source / "adapters.safetensors"))
    converted = {}
    for key, tensor in weights.items():
        layer, leaf = key.rsplit(".", 1)
        if leaf not in ("lora_a", "lora_b") or tensor.ndim != 2:
            raise ValueError("仅支持标准线性层 MLX LoRA 转 PEFT")
        converted[f"base_model.model.{layer}.{leaf[:-1]}{leaf[-1].upper()}.weight"] = tensor.T.contiguous()
    save_file(converted, str(dest / "adapter_model.safetensors"), metadata={"format": "pt"})
    params = adapter["lora_parameters"]
    config = dict(
        peft_type="LORA",
        task_type="CAUSAL_LM",
        r=params["rank"],
        lora_alpha=params["rank"] * params["scale"],
        lora_dropout=params["dropout"],
        target_modules=params["keys"],
        base_model_name_or_path=adapter["model"],
    )
    (dest / "adapter_config.json").write_text(json.dumps(config, indent=2))


def export_adapter(source, dest, adapter, opts, converter):
    if not adapter:
        raise ValueError("请选择包含适配器的检查点")
    mlx = "lora_parameters" in adapter
    fmt = "peft" if opts.get("gguf") else opts.get("adapter_format")
    if fmt == "mlx" and not mlx:
        raise ValueError("导出 MLX 适配器需要 MLX 训练产物")
    if mlx and fmt == "peft":
        peft_from_mlx(source, dest, adapter)
    else:
        copy_asset(source, dest, "adapter_config.json")
        copy_asset(source, dest, "adapters.safetensors" if mlx else "adapter_model.safetensors")
    for name in TOKENIZER_FILES:
        if (source / name).is_file():
            copy_asset(source, dest, name)
    if opts.get("gguf"):
        script = converter / "convert_lora_to_gguf.py"
        if not script.is_file():
            raise ValueError(
                "请通过 BQTRAIN_LLAMA_CONVERTER_DIR 指定含 convert_lora_to_gguf.py 的 llama.cpp 源码目录"
            )
        fmt = opts.get("gguf_outtype", "f16").lower()
        if fmt not in {"f32", "f16", "bf16", "q8_0"}:
            raise ValueError("无效 GGUF LoRA 精度")
        cmd = [
            sys.executable,
            "-B",
            str(script),
            str(dest),
            "--outfile",
            str(dest / f"adapter-{fmt}.gguf"),
            "--outtype",
            fmt,
        ]
        base = adapter.get("model") or adapter.get("base_model_name_or_path")
        if base and Path(base).is_dir():
            cmd.extend(["--base", base])
        subprocess.run(cmd, check=True)


def mlx_export(source, dest, adapter, kind, native_gguf, reviewed=False):
    import mlx.core as mx
    from apple import save_weights
    from mlx.utils import tree_flatten, tree_unflatten
    from mlx_lm import load
    from mlx_lm.tuner.utils import load_adapters
    from mlx_lm.utils import dequantize_model, quantize_model

    base = adapter.get("model") or str(source)
    model, tok, cfg = load(base, return_config=True, trust_remote_code=reviewed and str(base) == str(source))
    if adapter and kind != "base":
        if adapter.get("load_in_4bit") and not cfg.get("quantization"):
            model, cfg = quantize_model(model, cfg, 64, 4)
        load_adapters(model, str(source))
        layers = [
            (name, layer.fuse(dequantize=True))
            for name, layer in model.named_modules()
            if hasattr(layer, "fuse")
        ]
        model.update_modules(tree_unflatten(layers))
    if kind != "base":
        if cfg.get("quantization"):
            model = dequantize_model(model)
            cfg.pop("quantization", None)
            cfg.pop("quantization_config", None)
        model.set_dtype(mx.float16)
        cfg["dtype"] = "float16"
    if native_gguf:
        # mlx-lm's converter writes the Llama architecture into GGUF metadata.
        if cfg.get("model_type") not in {"llama", "mistral", "mixtral"}:
            raise ValueError("该架构需要通过 BQTRAIN_LLAMA_CONVERTER_DIR 指定独立 llama.cpp 转换器")
        rope = cfg.get("rope_parameters") or {}
        if rope.get("rope_type", "default") != "default":
            raise ValueError("该 RoPE 配置需要独立 llama.cpp 转换器")
        cfg.setdefault("rope_theta", rope.get("rope_theta", 10000))
        tok.save_pretrained(dest)
        write_llama_gguf(dest, tree_flatten(model.parameters()), cfg, tok)
        return
    save_weights(dest, base, model, tok, cfg)


def write_llama_gguf(dest, tensors, cfg, tok):
    """Use mlx-lm's Llama mapping with the typed vocabulary expected by llama.cpp."""
    import mlx.core as mx
    from mlx_lm.gguf import (
        HfVocab,
        permute_weights,
        prepare_metadata,
        translate_weight_names,
    )

    vocabulary = HfVocab.load(dest)
    meta = prepare_metadata(cfg, vocabulary)
    # mlx-lm 0.32 emits uint32 here, whereas llama.cpp requires int32.
    field = "tokenizer.ggml.token_type"
    meta[field] = meta[field].astype(mx.int32)
    if isinstance(tok.chat_template, str) and tok.chat_template:
        meta["tokenizer.chat_template"] = tok.chat_template
    tokenizer = json.loads((dest / "tokenizer.json").read_text())
    model = tokenizer.get("model", {})
    pre = tokenizer.get("pre_tokenizer") or {}
    if model.get("type") == "BPE" and pre.get("type") == "ByteLevel":
        meta["tokenizer.ggml.model"] = "gpt2"
        meta["tokenizer.ggml.pre"] = "gpt-2"
        meta["tokenizer.ggml.merges"] = [" ".join(m) if isinstance(m, list) else m for m in model["merges"]]
    elif not (dest / "tokenizer.model").is_file() and not model.get("byte_fallback"):
        raise ValueError("此分词器需要独立 llama.cpp 转换器，请配置 BQTRAIN_LLAMA_CONVERTER_DIR")
    weights = {}
    for name, value in tensors:
        if name.endswith(".q_proj.weight"):
            value = permute_weights(value, cfg["num_attention_heads"])
        elif name.endswith(".k_proj.weight"):
            value = permute_weights(value, cfg.get("num_key_value_heads", cfg["num_attention_heads"]))
        weights[translate_weight_names(name)] = value.astype(mx.float32 if value.ndim == 1 else mx.float16)
    mx.save_gguf(str(dest / "model-f16.gguf"), weights, meta)


def model_task(source, adapter):
    """Choose a model class without executing a class named by the input."""
    task = adapter.get("task_type")
    if task == "SEQ_CLS":
        return "classification"
    if task == "FEATURE_EXTRACTION" or (source / "modules.json").is_file():
        return "embedding"
    base = Path(adapter.get("base_model_name_or_path") or source)
    cfg = base / "config.json"
    cfg = json.loads(cfg.read_text()) if base.is_absolute() and cfg.is_file() else {}
    architecture = (adapter.get("auto_mapping") or {}).get("base_model_class") or (
        cfg.get("architectures") or [""]
    )[0]
    if architecture.endswith("ForSequenceClassification"):
        return "classification"
    if cfg.get("model_type") == "whisper" or architecture.startswith("Whisper"):
        return "audio"
    if cfg.get("vision_config") or architecture.endswith("ForConditionalGeneration"):
        return "vision"
    return "text"


def torch_export(source, dest, adapter, kind, opts, cuda, task):
    base = adapter.get("base_model_name_or_path") or str(source)
    load_options = opts.get("_load") or {}
    prune = opts.get("reap")
    if prune:
        from unsloth.models.reap import reap_prune
    elif cuda and task in ("text", "vision"):
        from unsloth import FastLanguageModel, FastVisionModel

        loader = FastVisionModel if task == "vision" else FastLanguageModel
        model, tok = loader.from_pretrained(
            base if kind == "base" else str(source),
            load_in_4bit=load_options.get("load_in_4bit", False),
            offload_layers=load_options.get("offload_layers", 0),
            max_seq_length=load_options.get("max_seq_length", 2048),
            trust_remote_code=bool(opts.get("_reviewed") and str(base) == str(source)),
        )
        if kind == "gguf":
            model.save_pretrained_gguf(
                str(dest), tok, quantization_method=[v.lower() for v in opts["quantization_method"]]
            )
        elif kind == "merged":
            method = "merged_4bit_forced" if opts.get("format_type") == "4-bit (FP4)" else "merged_16bit"
            model.save_pretrained_merged(str(dest), tok, save_method=method)
        else:
            model.save_pretrained(str(dest), safe_serialization=True)
            tok.save_pretrained(str(dest))
        return
    import torch
    import transformers as tf
    from peft import PeftModel

    loader = {
        "vision": tf.AutoModelForImageTextToText,
        "audio": tf.AutoModelForSpeechSeq2Seq,
        "classification": tf.AutoModelForSequenceClassification,
        "embedding": tf.AutoModel,
        "text": tf.AutoModelForCausalLM,
    }[task]
    model = loader.from_pretrained(
        base,
        trust_remote_code=bool(opts.get("_reviewed") and str(base) == str(source)),
        use_safetensors=True,
        dtype="auto",
    )
    if adapter and kind != "base":
        # PEFT's safe_merge casts the delta to the base dtype before
        # addition. Use the normal single-rounding merge, then validate the
        # actual output precision (including overflow from the FP16 cast).
        model = PeftModel.from_pretrained(model, str(source), local_files_only=True).merge_and_unload()
    if kind != "base":
        model.half()
        for name, param in model.named_parameters():
            for block in param.detach().reshape(-1).split(1 << 20):
                if not torch.isfinite(block).all():
                    raise ValueError(f"合并后的 FP16 权重包含非有限值：{name}")
    processor = tf.AutoProcessor if task in ("vision", "audio") else tf.AutoTokenizer
    assets = base
    if kind != "base" and (source / "tokenizer_config.json").is_file():
        if processor is tf.AutoTokenizer or (source / "processor_config.json").is_file():
            assets = str(source)
    tok = processor.from_pretrained(
        assets, trust_remote_code=bool(opts.get("_reviewed") and str(assets) == str(source))
    )
    if prune:
        from samples import dataset

        calibration = prune["dataset"]
        if Path(calibration).is_absolute():
            calibration = dataset({"local_datasets": [calibration], "dataset_streaming": True})
        reap_prune(
            model,
            tok,
            sparsity=prune["sparsity"],
            dataset=calibration,
            num_calibration_samples=prune["num_calibration_samples"],
            max_seq_length=load_options.get("max_seq_length", 2048),
            save_directory=str(dest),
            device=torch.device("cuda" if cuda else "cpu"),
        )
        return
    model.save_pretrained(dest)
    tok.save_pretrained(dest)


def gguf_export(dest, converter, quantizer, opts):
    fp = dest / "model-f16.gguf"
    if not fp.is_file():
        script = converter / "convert_hf_to_gguf.py"
        if not script.is_file():
            raise ValueError(
                "请通过 BQTRAIN_LLAMA_CONVERTER_DIR 指定含 convert_hf_to_gguf.py 的 llama.cpp 源码目录"
            )
        subprocess.run(
            [sys.executable, "-B", str(script), str(dest), "--outfile", str(fp), "--outtype", "f16"],
            check=True,
        )
    if not fp.is_file():
        raise ValueError("转换器未生成 GGUF 文件")
    quants = {q.upper() for q in opts["quantization_method"]}
    for q in sorted(quants - {"F16"}):
        if not quantizer.is_file():
            raise ValueError("请先安装含 llama-quantize 的独立 llama.cpp，或仅选择 F16")
        args = [str(quantizer)]
        if opts.get("imatrix_path"):
            args.extend(["--imatrix", opts["imatrix_path"]])
        subprocess.run([*args, str(fp), str(dest / f"model-{q}.gguf"), q], check=True)
    if "F16" not in quants:
        fp.unlink()
    for file in dest.glob("*.safetensors*"):
        file.unlink()


def export(c, backend):
    source, dest, opts, kind = Path(c["source"]), Path(c["output"]), c["options"], c["kind"]
    if not source.is_absolute():
        from decision import HEAD_FILES
        from huggingface_hub import snapshot_download

        patterns = [*ADAPTER_FILES, *TOKENIZER_FILES, *HEAD_FILES]
        if kind != "lora":
            patterns.extend(
                [
                    "config.json",
                    "generation_config.json",
                    "model*.safetensors",
                    "model.safetensors.index.json",
                ]
            )
        source = Path(snapshot_download(c["source"], allow_patterns=patterns))
    adapter_file = source / "adapter_config.json"
    adapter = json.loads(adapter_file.read_text()) if adapter_file.is_file() else {}
    converter = Path(c.get("converter_dir") or c.get("llama_dir") or ".")
    quantizer = Path(c.get("llama_dir") or ".") / (
        "llama-quantize.exe" if sys.platform == "win32" else "llama-quantize"
    )
    if (source / "unsloth_decision_config.json").is_file():
        if opts.get("_compress"):
            raise ValueError("决策模型请导出原生适配器或 16 位权重")
        if opts.get("reap"):
            raise ValueError("决策头不支持专家裁剪")
        if kind == "lora" and adapter and not opts.get("gguf") and not opts.get("adapter_format"):
            from decision import HEAD_FILES

            export_adapter(source, dest, adapter, opts, converter)
            for name in HEAD_FILES:
                if (source / name).is_file():
                    copy_asset(source, dest, name)
            return {"saved": True}
        if kind not in ("merged", "base") or backend == "cpu" or (kind == "base" and adapter):
            raise ValueError("结构化决策模型支持原始适配器和合并权重导出")
        from decision import save_decision, standalone_laya
        from unsloth import FastDecisionModel

        standalone_laya(required=(source / "kev_head.safetensors").is_file())
        model, tok = FastDecisionModel.from_pretrained(
            model_name=str(source),
            local_files_only=True,
            load_in_4bit=False,
            use_gradient_checkpointing=False,
        )
        save_decision(model, tok, dest, True)
        return {"saved": True}
    task = model_task(source, adapter)
    if opts.get("_compress") and task != "text":
        raise ValueError("该压缩方法只支持因果语言模型")
    if opts.get("reap") and task != "text":
        raise ValueError("REAP 仅适用于因果语言 MoE 模型")
    if task != "text" and (kind == "gguf" or opts.get("gguf")):
        raise ValueError("该模型需要专用的 GGUF 转换器，请改用适配器或合并权重导出")
    if task != "text" and opts.get("format_type") == "4-bit (FP4)":
        raise ValueError("此类模型请使用 16 位合并")
    if kind == "lora":
        export_adapter(source, dest, adapter, opts, converter)
    else:
        if opts.get("reap") and "lora_parameters" in adapter:
            from tempfile import TemporaryDirectory

            with TemporaryDirectory(dir=Path.cwd()) as temp:
                merged = Path(temp)
                mlx_export(source, merged, adapter, kind, False, opts.get("_reviewed", False))
                torch_export(merged, dest, {}, kind, opts, False, task)
        elif (
            backend == "mlx"
            and task == "text"
            and not opts.get("reap")
            and (not adapter or "lora_parameters" in adapter)
        ):
            mlx_export(
                source,
                dest,
                adapter,
                kind,
                kind == "gguf" and not (converter / "convert_hf_to_gguf.py").is_file(),
                opts.get("_reviewed", False),
            )
        else:
            torch_export(source, dest, adapter, kind, opts, backend == "cuda", task)
        if kind == "gguf" and (backend != "cuda" or opts.get("reap")):
            gguf_export(dest, converter, quantizer, opts)
    if kind == "gguf" and not any(dest.glob("*.gguf")):
        raise ValueError("转换器未生成 GGUF 文件")
    return {"saved": True}


def publish(c):
    from huggingface_hub import HfApi

    hub = HfApi()
    repo = c["repo"]
    hub.create_repo(repo, private=c["private"], exist_ok=True)
    if c["private"] and not hub.repo_info(repo).private:
        raise ValueError("目标仓库是公开的，未发布文件")
    hub.upload_folder(folder_path=c["directory"], repo_id=repo, allow_patterns=c["files"])
    return {"published": True}
