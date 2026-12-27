"""Exercise portable and calibrated quantization on a local, random model."""

import json
import sys
from pathlib import Path

import torch
from transformers import (
    AutoModelForCausalLM,
    AutoTokenizer,
    LlamaConfig,
    LlamaForCausalLM,
)


def prepare(folder):
    sys.path.insert(0, str(Path(__file__).parent))
    from tiny_model import make

    make(folder / "tokenizer")
    tok = AutoTokenizer.from_pretrained(folder / "tokenizer", local_files_only=True)
    cfg = LlamaConfig(
        vocab_size=len(tok),
        hidden_size=128,
        intermediate_size=256,
        num_hidden_layers=2,
        num_attention_heads=4,
        num_key_value_heads=2,
        max_position_embeddings=512,
        bos_token_id=1,
        eos_token_id=2,
        pad_token_id=3,
    )
    LlamaForCausalLM(cfg).half().save_pretrained(folder / "base")
    tok.save_pretrained(folder / "base")
    (folder / "calibration.jsonl").write_text(
        "".join(json.dumps({"text": f"The color of item {n} is blue."}) + "\n" for n in range(10))
    )


def verify(folder, methods):
    for method in methods:
        model_dir = folder / method
        data = json.loads((model_dir / "config.json").read_text())["quantization_config"]
        assert data["quant_method"] == ("torchao" if method.startswith("torchao") else "compressed-tensors")
        assert not (model_dir / "recipe.yaml").exists()
        assert not (model_dir / "calibration.jsonl").exists()
        model = AutoModelForCausalLM.from_pretrained(
            model_dir,
            local_files_only=True,
            dtype=torch.bfloat16,
            device_map={"": "cpu"},
            use_safetensors=True,
        )
        tok = AutoTokenizer.from_pretrained(model_dir, local_files_only=True)
        with torch.no_grad():
            assert torch.isfinite(model(**tok("Hello", return_tensors="pt")).logits).all(), method
        print("reloaded", method)


if __name__ == "__main__":
    path = Path(sys.argv[2])
    if sys.argv[1] == "prepare":
        prepare(path)
    else:
        verify(path, sys.argv[3:])
