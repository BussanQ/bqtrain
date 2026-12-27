"""Generate offline targets for all three drafter strategies."""

import shutil
import sys
from pathlib import Path

import torch
import transformers as tf

sys.path.insert(0, str(Path(__file__).parent))
from tiny_model import make

root = Path(sys.argv[1])
make(root / "llama")
tok = tf.AutoTokenizer.from_pretrained(root / "llama")
kwargs = dict(
    vocab_size=len(tok),
    hidden_size=64,
    head_dim=16,
    intermediate_size=128,
    num_hidden_layers=4,
    num_attention_heads=4,
    num_key_value_heads=2,
    max_position_embeddings=1024,
    bos_token_id=1,
    eos_token_id=2,
    pad_token_id=3,
)
torch.manual_seed(3407)
for name in ("qwen3", "qwen3_5_text"):
    path = root / name
    if name == "qwen3":
        model = tf.Qwen3ForCausalLM(tf.Qwen3Config(**kwargs))
    else:
        model = tf.Qwen3_5ForCausalLM(
            tf.Qwen3_5TextConfig(
                **kwargs,
                layer_types=["full_attention"] * 4,
                rope_parameters={
                    "rope_type": "default",
                    "rope_theta": 10000.0,
                    "mrope_section": [2, 3, 3],
                    "partial_rotary_factor": 1.0,
                },
            )
        )
    model.half().save_pretrained(path)
    tok.save_pretrained(path)
    shutil.copyfile(root / "llama" / "example.jsonl", path / "example.jsonl")
