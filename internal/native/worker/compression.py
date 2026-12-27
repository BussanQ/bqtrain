"""Only quantize a local, merged model staged by Go. No dependency installation."""

import json
from pathlib import Path

SCHEMES = {
    "fp8": "FP8_DYNAMIC",
    "fp8_static": "FP8",
    "w8a8": "W8A8",
    "w4a16": "W4A16",
    "mxfp4": "MXFP4",
    "mxfp8": "MXFP8",
    "nvfp4": "NVFP4",
}


def portable(method):
    from torchao.quantization import Float8WeightOnlyConfig, Int8WeightOnlyConfig
    from transformers import TorchAoConfig

    if method == "torchao_fp8":
        config = Float8WeightOnlyConfig()
    else:
        config = Int8WeightOnlyConfig(version=2)
    return TorchAoConfig(quant_type=config)


def capabilities():
    methods = []
    problems = []
    try:
        import torch
        import transformers
    except ImportError:
        return dict(ready=False, methods=[], blocked_reason="压缩环境需要 PyTorch 和 Transformers")
    for method in ("torchao_fp8", "torchao_int8"):
        try:
            portable(method)
        except Exception:
            continue
        methods.append(method)
    if not methods:
        problems.append("未找到可用的 torchao")
    try:
        from compressed_tensors.quantization import preset_name_to_scheme
        from llmcompressor import oneshot
        from llmcompressor.modifiers.quantization import QuantizationModifier

        if callable(oneshot) and callable(QuantizationModifier):
            for method, preset in SCHEMES.items():
                try:
                    preset_name_to_scheme(preset, targets=["Linear"])
                except Exception:
                    continue
                methods.append(method)
    except Exception:
        problems.append("未找到兼容的 llmcompressor 和 compressed-tensors")
    return dict(
        ready=bool(methods),
        methods=methods,
        blocked_reason="，".join(problems),
        torch=torch.__version__,
        transformers=transformers.__version__,
    )


def calibration_data(file, count, tok):
    import itertools

    from datasets import Dataset
    from samples import dataset, messages

    stream = dataset({"local_datasets": [file], "dataset_streaming": True})
    records = []
    for row in itertools.islice(stream, count):
        text = row.get("text") or row.get("content")
        if not isinstance(text, str):
            turns = messages(row, {})
            if turns and tok.chat_template:
                text = tok.apply_chat_template(turns, tokenize=False)
        if not isinstance(text, str) or not text.strip():
            raise ValueError("校准数据需要非空 text 列或可套用模板的对话")
        records.append({"text": text})
    if not records:
        raise ValueError("校准数据为空")
    return Dataset.from_list(records)


def compress(c, backend):
    import torch
    from transformers import AutoModelForCausalLM, AutoTokenizer

    source, dest = Path(c["source"]), Path(c["output"])
    method = c["method"]
    local = dict(trust_remote_code=False, local_files_only=True)
    tok = AutoTokenizer.from_pretrained(source, **local)
    load = dict(**local, use_safetensors=True, dtype=torch.bfloat16)
    if method in ("torchao_fp8", "torchao_int8"):
        # An automatic placement on MPS cannot represent all float8 operations.
        # CPU preparation also works for weights destined for another machine.
        model = AutoModelForCausalLM.from_pretrained(
            source, device_map={"": "cpu"}, quantization_config=portable(method), **load
        )
        model.save_pretrained(dest, safe_serialization=True)
    else:
        from llmcompressor import oneshot
        from llmcompressor.modifiers.quantization import QuantizationModifier

        device = "cuda:0" if backend == "cuda" and torch.cuda.is_available() else "cpu"
        model = AutoModelForCausalLM.from_pretrained(source, device_map={"": device}, **load)
        options = {}
        if method in ("fp8_static", "nvfp4"):
            ds = calibration_data(c["calibration"], c["samples"], tok)
            options.update(
                dataset=ds,
                tokenizer=tok,
                num_calibration_samples=len(ds),
                max_seq_length=c["max_seq_length"],
                pipeline="basic",
            )
        recipe = QuantizationModifier(targets="Linear", scheme=SCHEMES[method], ignore=["lm_head"])
        try:
            oneshot(model=model, recipe=recipe, **options)
        except ValueError as error:
            if "group_size" in str(error):
                raise ValueError("模型层宽与所选量化分组不兼容，请选择其他精度") from error
            raise
        model.save_pretrained(dest, save_compressed=True)
    tok.save_pretrained(dest)
    conf = json.loads((dest / "config.json").read_text())
    if not conf.get("quantization_config") or not any(dest.glob("model*.safetensors")):
        raise ValueError("压缩库未生成带量化配置的 Safetensors 模型，请检查依赖版本")
    return dict(saved=True)
