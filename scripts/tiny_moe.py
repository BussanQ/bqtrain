"""Tiny offline MoE fixture for export, calibration and reload."""

import json
import sys
from pathlib import Path

import torch
import transformers as tf

sys.path.insert(0, str(Path(__file__).parent))
from tiny_model import make


def prepare(root):
    make(root / "tokenizer")
    tok = tf.AutoTokenizer.from_pretrained(root / "tokenizer")
    cfg = tf.Qwen3MoeConfig(
        vocab_size=len(tok),
        hidden_size=32,
        intermediate_size=64,
        num_hidden_layers=2,
        num_attention_heads=4,
        num_key_value_heads=2,
        head_dim=8,
        max_position_embeddings=256,
        moe_intermediate_size=24,
        num_experts=8,
        num_experts_per_tok=2,
        bos_token_id=1,
        eos_token_id=2,
        pad_token_id=3,
    )
    tf.Qwen3MoeForCausalLM(cfg).half().save_pretrained(root / "base")
    tok.save_pretrained(root / "base")
    (root / "calibration.jsonl").write_text(
        "".join(json.dumps({"text": f"The color of item {i} is blue."}) + "\n" for i in range(10))
    )


def verify(path):
    model = tf.AutoModelForCausalLM.from_pretrained(path, local_files_only=True)
    tok = tf.AutoTokenizer.from_pretrained(path, local_files_only=True)
    assert model.config.num_experts == 6
    with torch.no_grad():
        result = model(**tok("blue", return_tensors="pt"))
        assert torch.isfinite(result.logits).all()
    kept = json.loads((path / "unsloth_reap.json").read_text())["kept_experts"]
    assert len(kept) == 2 and all(len(v) == 6 for v in kept.values())


if __name__ == "__main__":
    (prepare if sys.argv[1] == "prepare" else verify)(Path(sys.argv[2]))
