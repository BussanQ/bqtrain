"""Write a deterministic random text-only GGUF for offline engine tests."""

import sys
from pathlib import Path

import gguf
import numpy as np


def make(path: Path):
    if path.exists():
        raise FileExistsError(path)
    writer = gguf.GGUFWriter(path, "llama")
    writer.add_name("BQ-Tiny")
    writer.add_context_length(2048)
    writer.add_embedding_length(64)
    writer.add_block_count(2)
    writer.add_feed_forward_length(128)
    writer.add_head_count(4)
    writer.add_head_count_kv(4)
    writer.add_layer_norm_rms_eps(1e-5)
    writer.add_tokenizer_model("llama")
    tokens = ["<unk>", "<s>", "</s>"] + [f"<0x{i:02X}>" for i in range(256)]
    tokens += list("▁abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789")
    writer.add_token_list(tokens)
    writer.add_token_scores([0.0] * len(tokens))
    writer.add_token_types([2, 3, 3] + [6] * 256 + [1] * (len(tokens) - 259))
    writer.add_bos_token_id(1)
    writer.add_eos_token_id(2)
    writer.add_chat_template(
        "{% for message in messages %}{{ message['role'] + ': ' + message['content'] + '\\n' }}{% endfor %}assistant: "
    )
    rng = np.random.default_rng(726)

    def weight(name, rows, cols):
        data = rng.normal(0, 0.02, (rows, cols)).astype(np.float16)
        if name == "output.weight":
            data[:259] = 0
        writer.add_tensor(name, data)

    weight("token_embd.weight", len(tokens), 64)
    weight("output.weight", len(tokens), 64)
    writer.add_tensor("output_norm.weight", np.ones(64, dtype="f"))
    for i in range(2):
        prefix = f"blk.{i}."
        for k in ("attn_norm", "ffn_norm"):
            writer.add_tensor(prefix + k + ".weight", np.ones(64, dtype="f"))
        for k in ("attn_q", "attn_k", "attn_v", "attn_output"):
            weight(prefix + k + ".weight", 64, 64)
        for k in ("ffn_gate", "ffn_up"):
            weight(prefix + k + ".weight", 128, 64)
        weight(prefix + "ffn_down.weight", 64, 128)
    writer.write_header_to_file()
    writer.write_kv_data_to_file()
    writer.write_tensors_to_file()
    writer.close()


def adapter(path: Path, seed: int):
    if path.exists():
        raise FileExistsError(path)
    writer = gguf.GGUFWriter(path, "llama")
    writer.add_type("adapter")
    writer.add_string("adapter.type", "lora")
    writer.add_float32("adapter.lora.alpha", 4.0)
    rng = np.random.default_rng(seed)
    for i in range(2):
        for kind, shape in [("a", (4, 64)), ("b", (64, 4))]:
            writer.add_tensor(
                f"blk.{i}.attn_q.weight.lora_{kind}", rng.normal(0, 0.03, shape).astype(np.float16)
            )
    writer.write_header_to_file()
    writer.write_kv_data_to_file()
    writer.write_tensors_to_file()
    writer.close()


if __name__ == "__main__":
    make(Path(sys.argv[1]).resolve())
    for i, name in enumerate(sys.argv[2:]):
        adapter(Path(name).resolve(), 902 + i)
