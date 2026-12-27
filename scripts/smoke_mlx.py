"""Called only from TestMLXWorkflow. The test owns a private, temporary server."""

import json
import math
import os
import shutil
import sys
import time
from pathlib import Path
from uuid import uuid4

import httpx
import numpy as np
from safetensors.numpy import load_file


def check(response):
    if not 200 <= response.status_code < 300:
        raise ValueError(f"HTTP {response.status_code} {response.text[:650]}")
    result = response.json() if response.content else {}
    if result.get("_deferred_error") or result.get("status") == "error":
        raise RuntimeError(str(result)[:650])
    return result


def workflow(api):
    model = Path.cwd() / "tiny-llama"

    def post(route, **body):
        return check(api.post(route, json=body))

    installed = post("train/runtime")
    assert installed["backend"] == "mlx" and installed["versions"]["mlx-lm"], installed
    post(
        "inference/load",
        model_path=str(model),
        require_idle=True,
        load_in_4bit=False,
        max_seq_length=512,
        load_request_id=str(uuid4()),
    )
    try:
        response = api.post(
            "inference/chat/completions",
            headers={"X-BQTrain-Events": "1"},
            json={
                "messages": [{"role": "user", "content": "red or blue?"}],
                "model": str(model),
                "stream": True,
                "max_tokens": 6,
                "temperature": 0,
                "enable_tools": False,
            },
        )
        assert response.status_code == 200, response.text[:512]
        events = [ln[5:].strip() for ln in response.iter_lines() if ln.startswith("data:")]
        assert events and events[-1] == "[DONE]", "missing final SSE event"
        chunks = [json.loads(e) for e in events[:-1]]
        assert any(c.get("delta", {}).get("content") for e in chunks for c in e.get("choices", []))
        print("Streaming inference passed", flush=True)
    finally:
        post("inference/unload", model_path=str(model))

    post(
        "inference/load",
        model_path=str(model),
        engine="transformers",
        max_seq_length=512,
        load_request_id=str(uuid4()),
    )
    try:
        answer = post(
            "inference/chat/completions",
            model=str(model),
            max_tokens=4,
            temperature=0,
            messages=[{"role": "user", "content": "test"}],
            stream=False,
        )
        assert answer["choices"][0]["message"]["content"]
        print("Local Transformers inference passed", flush=True)
    finally:
        post("inference/unload", model_path=str(model))

    with (model / "example.jsonl").open("rb") as f:
        uploaded = check(
            api.post("datasets/upload", files={"file": ("sample.jsonl", f, "application/x-ndjson")})
        )
    request_id = str(uuid4())
    payload = dict(
        model_name=str(model),
        model_format="safetensors",
        training_type="LoRA/QLoRA",
        load_in_4bit=False,
        use_lora=True,
        max_seq_length=512,
        batch_size=1,
        gradient_accumulation_steps=1,
        learning_rate="2e-4",
        num_epochs=1,
        max_steps=3,
        save_steps=3,
        lora_r=4,
        lora_alpha=8,
        target_modules=["q_proj", "v_proj"],
        optim="adamw_torch",
        packing=False,
        format_type="alpaca",
        local_datasets=[uploaded["stored_path"]],
        train_on_completions=False,
        start_request_id=request_id,
        project_name="BQ-MLX",
    )
    preview = post(
        "train/token-preview",
        model_name=str(model),
        dataset_name=uploaded["stored_path"],
        max_seq_length=512,
        num_samples=1,
        train_on_completions=True,
    )
    assert preview["samples"][0]["num_trained"] > 0 and preview["samples"][0]["num_hidden"] > 0
    job = post("train/start", **payload)
    if not job.get("job_id"):
        raise RuntimeError(str(job)[:512])
    post(f"train/start-requests/{request_id}/acknowledge")
    for _ in range(210):
        time.sleep(1)
        status = check(api.get("train/status"))
        if status["phase"] == "completed":
            break
        if status["phase"] in {"failed", "error", "stopped", "cancelled"}:
            raise RuntimeError(status.get("error") or status.get("message"))
    else:
        raise TimeoutError("training did not complete")
    details = status["details"]
    assert details["step"] == 3 and math.isfinite(details["loss"])
    assert details["backend"] == "mlx" and details["memory_peaks"]["host_peak_rss_bytes"] > 0
    checkpoint = Path(details["output_dir"]) / "checkpoint-3"
    assert (checkpoint / "adapters.safetensors").is_file()
    print(f"3 training steps, finite loss {details['loss']:.6f}", flush=True)

    post("export/load-checkpoint", checkpoint_path=str(checkpoint), max_seq_length=512, load_in_4bit=False)
    try:
        post(
            "export/export/lora",
            save_directory="smoke-mlx",
            adapter_format="mlx",
            expected_checkpoint=str(checkpoint),
            push_to_hub=False,
        )
    finally:
        post("export/cleanup")
    data = load_file(str(Path("workspace/exports/smoke-mlx/adapters.safetensors")))
    assert len(data) == 16 and all(np.isfinite(t).all() for t in data.values())
    print(f"MLX LoRA export passed, {len(data)} finite tensors")
    post(
        "inference/load",
        model_path=str(checkpoint),
        is_lora=True,
        max_seq_length=512,
        load_request_id=str(uuid4()),
    )
    try:
        res = post(
            "inference/chat/completions",
            model=str(checkpoint),
            max_tokens=4,
            messages=[{"role": "user", "content": "test"}],
            stream=False,
        )
        assert res["choices"][0]["message"]["content"]
    finally:
        post("inference/unload", model_path=str(checkpoint))
    quantize = shutil.which("llama-quantize") and shutil.which("llama-server")
    q4nx = bool(os.getenv("BQTRAIN_Q4NX_CONVERTER_DIR"))
    if q4nx:
        assert quantize and check(api.get("system/hardware"))["q4nx_converter"]
    variants = ["F16", "Q8_0"] if quantize else ["F16"]
    if q4nx:
        variants.append("Q4_0")
    result = post(
        "export/run",
        load={"checkpoint_path": str(checkpoint)},
        merged=[{"save_directory": "fused", "format_type": "16-bit (FP16)"}],
        lora={"save_directory": "peft", "adapter_format": "peft"},
        gguf={"save_directory": "gguf", "quantization_method": variants, "npu_q4nx": q4nx},
    )
    assert result["phase"] == "success" and result["steps_done"] == 3, result
    exports = Path.cwd() / "workspace" / "exports"
    assert (exports / "fused" / "model.safetensors").is_file()
    assert not (exports / "peft" / "model.safetensors").exists()
    converted = load_file(str(exports / "peft" / "adapter_model.safetensors"))
    for key, weight in data.items():
        layer, field = key.rsplit(".", 1)
        dest = f"base_model.model.{layer}.{field[:-1]}{field[-1].upper()}.weight"
        np.testing.assert_equal(converted[dest], weight.T)
    assert (exports / "gguf" / "model-f16.gguf").read_bytes().startswith(b"GGUF")
    if q4nx:
        from safetensors import safe_open

        post(
            "export/convert/q4nx",
            save_directory="standalone-npu",
            base_model=str(model),
            gguf_path=str(exports / "gguf" / "model-Q4_0.gguf"),
        )
        for folder in (exports / "standalone-npu", exports / "gguf" / "npu-q4nx"):
            with safe_open(folder / "model.q4nx", framework="pt") as weights:
                assert len(weights.keys()) > 10
            for name in ("config.json", "tokenizer.json", "tokenizer_config.json"):
                assert (folder / name).read_bytes() == (model / name).read_bytes()
        print("Verified standalone and bundled AMD Q4NX conversion")
    for rel, options in [
        ("peft", {"is_lora": True, "engine": "transformers"}),
        ("fused", {"engine": "mlx-lm"}),
        *([("gguf/model-Q8_0.gguf", {"load_in_4bit": False})] if quantize else []),
    ]:
        path = str(exports / rel)
        post("inference/load", model_path=path, max_seq_length=512, load_request_id=str(uuid4()), **options)
        try:
            answer = post(
                "inference/chat/completions",
                model=path,
                max_tokens=8,
                temperature=0,
                messages=[{"role": "user", "content": "Hello"}],
                stream=False,
            )
            assert answer["choices"][0]["message"]["content"], answer
            print(f"Re-loaded {rel} for local inference", flush=True)
        finally:
            post("inference/unload", model_path=path)
    payload.update(resume_from_checkpoint=str(checkpoint), max_steps=5, start_request_id=str(uuid4()))
    child = post("train/start", **payload)
    for _ in range(90):
        state = check(api.get("train/status"))
        if not state["is_training_running"]:
            assert state["phase"] == "completed", state
            break
        time.sleep(1)
    record = check(api.get("train/runs/" + child["job_id"]))
    assert record["metrics"]["steps"] == [4, 5] and record["run"]["can_resume"]
    print("Masked token preview, LoRA chat and resume to step 5 passed")


if __name__ == "__main__":
    with httpx.Client(
        base_url=sys.stdin.readline().strip() + "/api/", timeout=180, trust_env=False
    ) as client:
        workflow(client)
