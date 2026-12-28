"""Materialize only the revision and Python files explicitly reviewed by the host."""

import hashlib
import os
import shutil
from pathlib import Path


def prepare_model(review):
    # Never use a previously populated dynamic module cache for an approved job.
    os.environ["HF_MODULES_CACHE"] = str(Path.cwd() / "reviewed_modules")
    source = Path(review["source"])
    files = review["files"]
    if not source.is_absolute():
        from huggingface_hub import snapshot_download

        source = Path(
            snapshot_download(
                review["source"],
                revision=review["revision"],
                endpoint=review["endpoint"],
                allow_patterns=[
                    *files,
                    "*.safetensors",
                    "*.safetensors.index.json",
                    "tokenizer.*",
                    "vocab.*",
                    "*.tiktoken",
                    "*.model",
                    "added_tokens.json",
                    "merges.txt",
                    "*.jinja",
                    "normalizer.json",
                    "*/tokenizer.*",
                    "*/vocab.*",
                    "*/merges.txt",
                    "*/special_tokens_map.json",
                    "*/added_tokens.json",
                    "*/chat_template.jinja",
                ],
            )
        )
    stage = Path.cwd() / "reviewed_model"
    stage.mkdir(mode=0o700)
    for name, digest in files.items():
        data = (source / name).read_bytes()
        if hashlib.sha256(data).hexdigest() != digest:
            raise ValueError("已授权的模型代码或配置发生变化，请重新检查和授权")
        target = stage / name
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(data)
    # Keep large weights out of the temporary directory's disk budget. The
    # staging directory never receives unreviewed modules or pickle weights.
    is_pipeline = "model_index.json" in files
    for item in source.rglob("*") if is_pipeline else source.iterdir():
        rel = item.relative_to(source)
        if (
            len(rel.parts) > 2
            or rel.as_posix() in files
            or not item.is_file()
            or any(part.startswith(".") for part in rel.parts)
        ):
            continue
        if len(rel.parts) > 1 and rel.parts[0] not in (
            "transformer",
            "text_encoder",
            "tokenizer",
            "scheduler",
            "vae",
        ):
            continue
        if not item.name.endswith((".safetensors", ".json", ".model", ".txt", ".jinja", ".tiktoken")):
            continue
        target = stage / rel
        target.parent.mkdir(parents=True, exist_ok=True)
        if item.name.endswith("config.json") or item.name in (
            "modules.json",
            "model_index.json",
            "modular_model_index.json",
        ):
            raise ValueError("模型配置发生变化，请重新授权")
        if item.suffix == ".safetensors":
            try:
                os.link(item.resolve(), target)
                continue
            except OSError:
                pass
        shutil.copyfile(item, target)
    return str(stage), str(source.resolve())


def apply_review(operation, data):
    config = data["config"]
    config["_reviewed"] = False
    config.pop("_original_model", None)
    if operation == "export":
        config["options"]["_reviewed"] = False
    review = data.get("review")
    if not review:
        return
    stage, original = prepare_model(review)
    config["_reviewed"] = True
    config["_original_model"] = original
    if operation == "export":
        config["source"] = stage
        config["options"]["_reviewed"] = True
    else:
        config["model_local_path"] = stage
