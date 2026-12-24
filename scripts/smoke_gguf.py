"""Build a deterministic, random GGUF, then exercise the private desktop gateway."""
import json
import os
import subprocess
import sys
from pathlib import Path
from uuid import uuid4

import httpx
import sentencepiece as spm

sys.path.insert(0, str(Path(__file__).resolve().parent))
from tiny_model import make


def fixture(root: Path) -> Path:
    source = root / "tiny-llama"
    make(source)
    # llama.cpp understands this tokenizer without a model-specific pre-tokenizer hash.
    spm.SentencePieceTrainer.train(
        input=str(source / "example.jsonl"), model_prefix=str(source / "tokenizer"),
        vocab_size=320, model_type="bpe", byte_fallback=True,
        unk_id=0, bos_id=1, eos_id=2, pad_id=3, num_threads=1, minloglevel=2,
    )
    (source / "tokenizer.json").unlink(missing_ok=True)
    (source / "chat_template.jinja").unlink(missing_ok=True)
    (source / "tokenizer_config.json").write_text(json.dumps({
        "tokenizer_class": "LlamaTokenizer", "eos_token": "</s>", "bos_token": "<s>",
        "unk_token": "<unk>", "pad_token": "<pad>", "model_max_length": 2048,
        "chat_template": "{{ bos_token }}{% for m in messages %}{{ m['role'] + ': ' + m['content'] + eos_token }}{% endfor %}{% if add_generation_prompt %}{{ 'assistant: ' }}{% endif %}",
    }))
    model = root / "BQ-Tiny-F16.gguf"
    result = subprocess.run(
        [sys.executable, "-B", os.environ.get("BQTRAIN_TEST_CONVERTER", str(root / "llama.cpp" / "convert_hf_to_gguf.py")),
         str(source), "--outfile", str(model), "--outtype", "f16"],
        capture_output=True, text=True, timeout=65,
    )
    if result.returncode or not model.is_file():
        raise RuntimeError(result.stderr[-1200:])
    return model


def verify(api: httpx.Client, model: Path):
    def post(route: str, **body):
        response = api.post(route, json=body)
        if response.status_code != 200:
            raise ValueError(f"{route} returned HTTP {response.status_code} {response.text[:400]}")
        return response.json()

    result = post("inference/load", model_path=str(model), require_idle=True, load_in_4bit=False,
                  max_seq_length=512, load_request_id=str(uuid4()))
    assert result.get("status") in ("loaded", "already_loaded"), str(result)[:450]
    try:
        status = api.get("inference/status").raise_for_status().json()
        active = status.get("active_model") or str(model)
        with api.stream("POST", "inference/chat/completions", headers={"X-Unsloth-Events": "1"}, json={
            "messages": [{"role": "user", "content": "apple"}],
            "model": active, "stream": True, "temperature": 0, "max_tokens": 8, "enable_tools": False,
        }) as response:
            assert response.status_code == 200
            events = [ln[5:].strip() for ln in response.iter_lines() if ln.startswith("data:")]
        assert events and events[-1] == "[DONE]"
        assert any(choice.get("delta", {}).get("content") for event in events[:-1]
                   for choice in json.loads(event).get("choices", []))
        print(f"GGUF inference passed, {len(events) - 1} SSE data frames followed by [DONE]")
    finally:
        post("inference/unload", model_path=str(model))


if __name__ == "__main__":
    with httpx.Client(base_url=sys.stdin.readline().strip() + "/api/", timeout=90, trust_env=False) as client:
        root = Path.cwd()
        model = fixture(root)
        verify(client, model)
        target = root / "BQ-Tiny-Q8_0.gguf"
        subprocess.run([str(root / "llama.cpp" / "llama-quantize"), str(model), str(target), "Q8_0", "1"],
                       check=True, capture_output=True, timeout=60)
        assert target.stat().st_size < model.stat().st_size
        verify(client, target)
