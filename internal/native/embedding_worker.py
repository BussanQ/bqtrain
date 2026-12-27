"""Offline encoder. The parent supplies batches through a private pipe."""

import base64
import json
import sys
from pathlib import Path

output, sys.stdout = sys.stdout, sys.stderr


def send(**payload):
    print(json.dumps(payload, ensure_ascii=False), file=output, flush=True)


def load(config):
    from sentence_transformers import SentenceTransformer

    folder = Path(config["path"])
    modules = folder / "modules.json"
    if modules.exists():
        for item in json.loads(modules.read_text()):
            if not item["type"].startswith("sentence_transformers.") or item["type"].split(".")[-1] not in {
                "Transformer",
                "Pooling",
                "Normalize",
                "Dense",
                "WeightedLayerPooling",
            }:
                raise ValueError("请选择只使用内置编码器和池化层的嵌入模型")
            if not (folder / item["path"]).resolve().is_relative_to(folder.resolve()):
                raise ValueError("不允许引用模型目录之外的模块")
    adapter = folder / "adapter_config.json"
    if adapter.exists():
        base = Path(json.loads(adapter.read_text()).get("base_model_name_or_path") or ".")
        if (
            not base.is_absolute()
            or not base.is_dir()
            or not (folder / "adapter_model.safetensors").is_file()
        ):
            raise ValueError("嵌入适配器需要可访问的本地基座和 Safetensors 权重")
    encoder = SentenceTransformer(
        str(folder),
        device=config["device"],
        trust_remote_code=False,
        local_files_only=True,
        model_kwargs={"use_safetensors": True},
    )
    return encoder


try:
    model = load(json.loads(sys.stdin.readline()))
    for line in sys.stdin:
        texts = json.loads(line)
        arr = model.encode(
            texts, batch_size=8, show_progress_bar=False, convert_to_numpy=True, normalize_embeddings=True
        ).astype("<f4")
        ids = model.tokenizer(texts, truncation=True, max_length=model.max_seq_length)["input_ids"]
        send(
            dimension=int(arr.shape[1]),
            tokens=sum(len(row) for row in ids),
            vectors=[base64.b64encode(row).decode("ascii") for row in arr],
        )
except Exception as exc:
    send(error=f"{type(exc).__name__}: {exc}")
