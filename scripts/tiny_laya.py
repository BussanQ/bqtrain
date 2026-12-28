"""Random ModernBERT marker head and tiny tokenizer for offline Laya integration."""

import json
import sys
from pathlib import Path

import torch
from laya.common import DecisionModel
from safetensors.torch import save_file
from tokenizers import Tokenizer, models, pre_tokenizers
from transformers import ModernBertConfig, ModernBertModel, PreTrainedTokenizerFast


def make(folder):
    folder.mkdir(parents=True)
    torch.manual_seed(42)
    words = "[PAD] [UNK] [CLS] [SEP] [MASK] is red blue sky sea water fire color ? question choice score noul".split()
    backend = Tokenizer(models.WordLevel({word: i for i, word in enumerate(words)}, unk_token="[UNK]"))
    backend.pre_tokenizer = pre_tokenizers.Whitespace()
    tok = PreTrainedTokenizerFast(
        tokenizer_object=backend,
        cls_token="[CLS]",
        mask_token="[MASK]",
        pad_token="[PAD]",
        sep_token="[SEP]",
        unk_token="[UNK]",
        model_max_length=512,
    )
    cfg = ModernBertConfig(
        vocab_size=len(tok),
        hidden_size=64,
        intermediate_size=128,
        num_hidden_layers=2,
        num_attention_heads=4,
        max_position_embeddings=512,
        pad_token_id=0,
        cls_token_id=2,
        sep_token_id=3,
        bos_token_id=2,
        eos_token_id=3,
        local_attention=128,
    )
    model = DecisionModel(ModernBertModel(cfg), head_layers=1, n_act=2)
    cfg.save_pretrained(folder / "encoder")
    tok.save_pretrained(folder / "tokenizer")
    save_file(model.state_dict(), str(folder / "model.safetensors"))
    (folder / "rl_agent_config.json").write_text(
        json.dumps(
            {
                "encoder": "offline",
                "temperature": [1.0, 1.0, 1.0],
                "head_layers": 1,
                "max_len": 512,
                "act_costs": {"ask": 1},
                "head_max_len": 128,
            }
        )
    )


if __name__ == "__main__":
    make(Path(sys.argv[1]))
