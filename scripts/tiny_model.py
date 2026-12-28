"""Generate a small, random Llama fixture for offline pipeline checks, never for user inference."""

import json
import sys
from pathlib import Path

import torch
from tokenizers import Tokenizer, models, trainers, pre_tokenizers, decoders
from transformers import LlamaConfig, LlamaForCausalLM, PreTrainedTokenizerFast


def make(out: Path, heads=4):
    out.mkdir(parents=True, exist_ok=False)
    torch.manual_seed(123)
    examples = [
        {"instruction": f"Repeat the color of item {i}", "input": f"The color is {color}.", "output": color}
        for i, color in enumerate(["red", "blue", "green", "yellow"] * 8)
    ]
    (out / "example.jsonl").write_text("".join(json.dumps(d) + "\n" for d in examples))
    tokens = ["<unk>", "<s>", "</s>", "<pad>", "<|user|>", "<|assistant|>", "<|system|>"]
    backend = Tokenizer(models.BPE(unk_token=tokens[0]))
    backend.pre_tokenizer = pre_tokenizers.ByteLevel(add_prefix_space=False)
    backend.decoder = decoders.ByteLevel()
    backend.train_from_iterator(
        [" ".join(row.values()) for row in examples],
        trainer=trainers.BpeTrainer(
            vocab_size=320,
            special_tokens=tokens,
            initial_alphabet=pre_tokenizers.ByteLevel.alphabet(),
            show_progress=False,
        ),
    )
    tok = PreTrainedTokenizerFast(
        tokenizer_object=backend,
        unk_token=tokens[0],
        bos_token=tokens[1],
        eos_token=tokens[2],
        pad_token=tokens[3],
        model_max_length=2048,
    )
    tok.chat_template = """{{ bos_token }}{% for message in messages %}{{ '<|' + message['role'] + '|>\\n' + message['content'] + eos_token + '\\n' }}{% endfor %}{% if add_generation_prompt %}{{ '<|assistant|>\\n' }}{% endif %}"""
    config = LlamaConfig(
        vocab_size=len(tok),
        hidden_size=64,
        intermediate_size=128,
        num_hidden_layers=4,
        num_attention_heads=heads,
        num_key_value_heads=2,
        max_position_embeddings=2048,
        bos_token_id=1,
        eos_token_id=2,
        pad_token_id=3,
    )
    LlamaForCausalLM(config).half().save_pretrained(out)
    tok.save_pretrained(out)
    print(out)


if __name__ == "__main__":
    make(Path(sys.argv[1]).resolve(), 2 if "--kv-test" in sys.argv else 4)
