"""Build a deterministic, random GGUF, then exercise the private desktop gateway."""

import json
import sys
from pathlib import Path
from uuid import uuid4

import httpx

sys.path.insert(0, str(Path(__file__).resolve().parent))
from tiny_model import make


def verify(api: httpx.Client, model: Path):
    def post(route: str, **body):
        response = api.post(route, json=body)
        if response.status_code != 200:
            raise ValueError(f"{route} returned HTTP {response.status_code} {response.text[:400]}")
        return response.json()

    result = post(
        "inference/load",
        model_path=str(model),
        require_idle=True,
        load_in_4bit=False,
        max_seq_length=512,
        load_request_id=str(uuid4()),
    )
    assert result.get("status") in ("loaded", "already_loaded"), str(result)[:450]
    try:
        status = api.get("inference/status").raise_for_status().json()
        active = status.get("active_model") or str(model)
        with api.stream(
            "POST",
            "inference/chat/completions",
            headers={"X-BQTrain-Events": "1"},
            json={
                "messages": [{"role": "user", "content": "apple"}],
                "model": active,
                "stream": True,
                "temperature": 0,
                "max_tokens": 8,
                "enable_tools": False,
            },
        ) as response:
            assert response.status_code == 200
            events = [ln[5:].strip() for ln in response.iter_lines() if ln.startswith("data:")]
        assert events and events[-1] == "[DONE]"
        assert any(
            choice.get("delta", {}).get("content")
            for event in events[:-1]
            for choice in json.loads(event).get("choices", [])
        )
        print(f"GGUF inference passed, {len(events) - 1} SSE data frames followed by [DONE]")
    finally:
        post("inference/unload", model_path=str(model))


if __name__ == "__main__":
    with httpx.Client(base_url=sys.stdin.readline().strip() + "/api/", timeout=90, trust_env=False) as client:
        root = Path.cwd()
        source = root / "tiny-llama"
        make(source)
        response = client.post(
            "export/run",
            json={
                "load": {"checkpoint_path": str(source)},
                "gguf": {"save_directory": "offline-gguf", "quantization_method": ["F16", "Q8_0"]},
            },
        )
        assert response.status_code == 200, response.text[:640]
        directory = Path(response.json()["outputs"][0]["output_path"])
        model = directory / "model-f16.gguf"
        target = directory / "model-Q8_0.gguf"
        assert target.stat().st_size < model.stat().st_size
        verify(client, model)
        verify(client, target)
