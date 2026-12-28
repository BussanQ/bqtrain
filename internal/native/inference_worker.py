"""Private single-model inference worker. The Go parent owns routing and lifetime."""

import hmac
import io
import base64
from contextlib import nullcontext
import json
import math
import os
import secrets
import select
import sys
import time
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

path, alias, limit, port, engine = sys.argv[1:]
secret = os.environ.pop("BQ_MODEL_KEY")
options = json.load(sys.stdin)
folder = Path(path)
processor = None
vision = options.get("processor", False)
adapter_config = folder / "adapter_config.json"
adapter = json.loads(adapter_config.read_text()) if adapter_config.is_file() else {}
if engine == "transformers":
    import torch
    from transformers import (
        AutoModelForCausalLM,
        AutoTokenizer,
        StoppingCriteria,
        TextIteratorStreamer,
    )

    base = adapter.get("base_model_name_or_path") if adapter else path
    if not base or not Path(base).is_absolute() or not Path(base).is_dir():
        raise ValueError("Transformers requires a local base model")
    if vision:
        from transformers import AutoProcessor, AutoModelForImageTextToText

        processor = AutoProcessor.from_pretrained(base, local_files_only=True, trust_remote_code=False)
        tokenizer = processor.tokenizer
    else:
        tokenizer = AutoTokenizer.from_pretrained(base, local_files_only=True, trust_remote_code=False)
    device = (
        "xpu"
        if hasattr(torch, "xpu") and torch.xpu.is_available()
        else "cuda"
        if torch.cuda.is_available()
        else "cpu"
    )
    if options.get("devices") and device == "cpu":
        raise ValueError("Requested GPU unavailable")
    loader = AutoModelForImageTextToText if vision else AutoModelForCausalLM
    extra = {}
    precision = options.get("precision")
    if precision == "int4":
        if device == "cpu":
            raise ValueError("4-bit Transformers inference requires a GPU")
        from transformers import BitsAndBytesConfig

        extra["quantization_config"] = BitsAndBytesConfig(
            load_in_4bit=True,
            bnb_4bit_quant_type="nf4",
            bnb_4bit_compute_dtype=torch.float16,
            bnb_4bit_use_double_quant=True,
        )
    model = loader.from_pretrained(
        base,
        device_map="auto" if options.get("parallel") else device,
        dtype={"fp16": torch.float16, "bf16": torch.bfloat16, "int4": torch.float16}.get(precision, "auto"),
        local_files_only=True,
        **extra,
        trust_remote_code=False,
        use_safetensors=True,
    )
    if adapter:
        from peft import PeftModel

        if not (folder / "adapter_model.safetensors").is_file():
            raise ValueError("PEFT requires Safetensors")
        model = PeftModel.from_pretrained(model, path, local_files_only=True)
    model.eval()
elif engine == "mlx-vlm":
    from mlx import core as mx
    from mlx_vlm import load, stream_generate

    if adapter or not vision:
        raise ValueError("MLX-VLM requires a local vision checkpoint")
    model, processor = load(str(folder), trust_remote_code=False, local_files_only=True)
    tokenizer = getattr(processor, "tokenizer", processor)
else:
    from mlx import core as mx
    from mlx_lm import load, stream_generate
    from mlx_lm.sample_utils import make_logits_processors, make_sampler

    base = adapter.get("model") if adapter else path
    if not base or not Path(base).is_absolute() or not Path(base).is_dir():
        raise ValueError("MLX requires a local base model")
    load_args = dict(
        return_config=True,
        trust_remote_code=False,
        tokenizer_config={"trust_remote_code": False, "local_files_only": True},
    )
    features = {k: options.get("mlx_" + k, False) for k in ("int8_prefill", "ane_prefill", "fast_verify")}
    offload = {
        "ple": options.get("mlx_ple_offload", "off"),
        "experts": options.get("mlx_expert_offload", "off"),
    }
    raw = json.loads((Path(base) / "config.json").read_text())
    cfg = raw.get("text_config") or raw
    automatic = any(
        cfg.get(k)
        for k in ("num_local_experts", "num_experts", "n_routed_experts", "hidden_size_per_layer_input")
    )
    manual = any(isinstance(v, (int, float)) and v > 0 for v in offload.values())
    if manual or automatic and "auto" in offload.values() and not adapter:
        from unsloth_zoo.mlx.loader import FastMLXModel

        dtype = None
        if options.get("mlx_preserve_dtype"):
            dtype = cfg.get("dtype") or cfg.get("torch_dtype")
        if options.get("precision") in ("fp16", "bf16"):
            dtype = mx.float16 if options["precision"] == "fp16" else mx.bfloat16
        model, tokenizer = FastMLXModel.from_pretrained(
            model_name=base,
            text_only=True,
            offload=offload,
            max_seq_length=int(limit),
            load_in_4bit=options.get("precision") == "int4",
            trust_remote_code=False,
            dtype=dtype,
        )
        config = raw
    else:
        model, tokenizer, config = load(base, **load_args)
        if options.get("precision") == "int4":
            from mlx_lm.utils import quantize_model

            model, config = quantize_model(model, config, 64, 4)
            model.eval()
        elif options.get("precision") in ("fp16", "bf16"):
            model.set_dtype(mx.float16 if options["precision"] == "fp16" else mx.bfloat16)
    if adapter:
        from mlx_lm.tuner.utils import load_adapters
        from mlx_lm.utils import quantize_model

        if adapter.get("load_in_4bit") and not config.get("quantization"):
            model, config = quantize_model(model, config, 64, 4)
        load_adapters(model, path)
        model.eval()
    draft = None
    generation_options = {}
    if options.get("draft"):
        draft, draft_tokenizer, _ = load(options["draft"], **load_args)
        if tokenizer.get_vocab() != draft_tokenizer.get_vocab():
            raise ValueError("The draft model must use the same token vocabulary")
        generation_options.update(draft_model=draft, num_draft_tokens=options["depth"])
    if options.get("kv_bits"):
        generation_options.update(
            kv_bits=int(options["kv_bits"]), kv_group_size=options["kv_group_size"], quantized_kv_start=0
        )
    if any(features.values()):
        from unsloth_zoo.mlx.generate import generation_mode
        from unsloth_zoo.mlx.inference import int8_prefill_available, fast_verify_available
        from unsloth_zoo.mlx.ane import ane_prefill_available, prepare_ane_prefill

        probes = {
            "int8_prefill": int8_prefill_available,
            "ane_prefill": ane_prefill_available,
            "fast_verify": fast_verify_available,
        }
        for feature, enabled in features.items():
            if enabled:
                verdict = probes[feature](model)
                if not verdict.available:
                    raise ValueError(f"{feature} unavailable: {verdict.reason}")
        if features["ane_prefill"]:
            prepare_ane_prefill(model)


def turbo_caches(model, bits):
    # Only the ordinary attention layers opt in. Rotating/sliding windows
    # and recurrent state objects keep the cache created by the model.
    from mlx_lm.models import cache
    from mlx_vlm.turboquant import TurboQuantKVCache

    caches = cache.make_prompt_cache(model)
    replacements = 0
    for i, entry in enumerate(caches):
        if type(entry) is cache.KVCache:
            caches[i] = TurboQuantKVCache(bits=bits)
            replacements += 1
    if not replacements:
        raise ValueError("No compatible full-attention layers for TurboQuant")
    return caches


def enable_turbo():
    # MLX-LM currently dispatches all caches exposing .bits to its affine
    # kernels. Route TurboQuant caches to MLX-VLM's matching attention only
    # inside this one worker, which exits when the model is unloaded.
    from mlx_lm.models import base
    from mlx_vlm.models.base import scaled_dot_product_attention as turbo_attention
    from mlx_vlm.turboquant import TurboQuantKVCache

    fallback = base.scaled_dot_product_attention

    def dispatch(queries, keys, values, cache, scale, mask, sinks=None):
        fn = turbo_attention if isinstance(cache, TurboQuantKVCache) else fallback
        return fn(queries, keys, values, cache, scale, mask, sinks)

    for name, module in list(sys.modules.items()):
        if (
            module is not None
            and name.startswith("mlx_lm.models.")
            and vars(module).get("scaled_dot_product_attention") is fallback
        ):
            module.scaled_dot_product_attention = dispatch


turbo = options.get("turbo_bits")
if turbo and engine == "mlx-lm":
    enable_turbo()
    turbo_caches(model, float(turbo))
template = options.get("template")
if template:
    tokenizer.chat_template = template
    if processor is not None:
        processor.chat_template = template


def inline_image(url):
    from PIL import Image, ImageOps

    header, sep, value = url.partition(",")
    if (
        not sep
        or header not in {"data:image/" + s + ";base64" for s in ("jpeg", "jpg", "png", "webp", "gif")}
        or len(value) > 32 << 20
    ):
        raise ValueError("Only embedded images are accepted")
    raw = base64.b64decode(value, validate=True)
    with Image.open(io.BytesIO(raw), formats=["JPEG", "PNG", "WEBP", "GIF"]) as image:
        if image.width * image.height > 24_000_000:
            raise ValueError("Image too large")
        return ImageOps.exif_transpose(image).convert("RGB")


def prompt(body):
    messages = []
    images = []
    pixels = 0
    for raw in body["messages"]:
        item = dict(raw)
        if "tool_calls" in raw:
            calls = []
            for call in raw["tool_calls"]:
                f = call["function"].copy()
                if isinstance(f.get("arguments"), str):
                    f["arguments"] = json.loads(f["arguments"])
                calls.append({**call, "function": f})
            item["tool_calls"] = calls
        content = item.get("content") or ""
        if isinstance(content, str):
            content = [{"type": "text", "text": content}]
        pieces = []
        for part in content:
            if part["type"] == "text" and isinstance(part["text"], str):
                pieces.append({"type": "text", "text": part["text"]})
            elif (
                part["type"] == "image_url"
                and item["role"] == "user"
                and vision
                and options.get("images")
                and len(images) < 16
            ):
                image = inline_image(part["image_url"]["url"])
                pixels += image.width * image.height
                if pixels > 48_000_000:
                    raise ValueError("Image budget exceeded")
                images.append(image)
                pieces.append({"type": "image"})
            else:
                raise ValueError("Unsupported message content")
        item["content"] = pieces if vision else "".join(part["text"] for part in pieces)
        messages.append(item)
    kwargs = {}
    effort = (body.get("chat_template_kwargs") or {}).get("reasoning_effort")
    if effort in ("minimal", "low", "medium", "high", "xhigh"):
        kwargs["reasoning_effort"] = effort
    thinking = (body.get("chat_template_kwargs") or {}).get("enable_thinking")
    if isinstance(thinking, bool):
        kwargs["enable_thinking"] = thinking
    if body.get("tools") and body.get("tool_choice") != "none":
        kwargs["tools"] = body["tools"]
    target = processor if vision else tokenizer
    return target.apply_chat_template(messages, tokenize=False, add_generation_prompt=True, **kwargs), images


def inputs(body):
    text, images = prompt(body)
    if not vision:
        return tokenizer.encode(text, add_special_tokens=False), text, None
    if engine == "mlx-vlm":
        # Older image processors reject tokenizer-specific padding options.
        # Supply already prepared image and text tensors to stream_generate.
        if not images:
            values = {"input_ids": mx.array([tokenizer.encode(text, add_special_tokens=False)])}
        else:
            try:
                result = processor(text=text, images=images, return_tensors="np")
                values = {k: mx.array(v) for k, v in result.items() if v is not None}
            except (TypeError, ValueError, AttributeError):
                from mlx_vlm.utils import prepare_inputs

                values = dict(
                    prepare_inputs(
                        processor,
                        images=images,
                        prompts=text,
                        image_token_index=getattr(model.config, "image_token_index", None),
                    )
                )
            if "attention_mask" in values:
                values["mask"] = values.pop("attention_mask")
    else:
        values = processor(text=text, images=images or None, return_tensors="pt", add_special_tokens=False).to(
            device
        )
        values = {
            k: (v.to(model.dtype) if hasattr(v, "is_floating_point") and v.is_floating_point() else v)
            for k, v in values.items()
        }
    return values["input_ids"][0].tolist(), text, values


def generate(body, tokens, maximum, rendered=None, prepared=None):
    if engine == "mlx-vlm":
        if body.get("seed") is not None:
            mx.random.seed(int(body["seed"]))
        params = {k: body[k] for k in ["temperature", "top_p", "top_k", "min_p"] if k in body}
        if body.get("repeat_penalty") is not None:
            params["repetition_penalty"] = body["repeat_penalty"]
        if turbo:
            params.update(kv_bits=float(turbo), kv_quant_scheme="turboquant", quantized_kv_start=0)
        elif options.get("kv_bits"):
            params.update(
                kv_bits=int(options["kv_bits"]),
                kv_quant_scheme="uniform",
                quantized_kv_start=0,
                kv_group_size=options["kv_group_size"],
            )
        yield from stream_generate(model, processor, prompt=rendered, max_tokens=maximum, **prepared, **params)
        return
    if engine == "mlx-lm":
        if body.get("seed") is not None:
            mx.random.seed(int(body["seed"]))
        sampler = make_sampler(
            temp=float(body.get("temperature", 0.7)),
            top_p=body.get("top_p", 1.0),
            top_k=body.get("top_k", 0),
            min_p=body.get("min_p", 0.0),
        )
        processors = make_logits_processors(
            repetition_penalty=body.get("repeat_penalty"),
            presence_penalty=body.get("presence_penalty"),
            frequency_penalty=body.get("frequency_penalty"),
        )
        context = (
            generation_mode(model, call="speculative" if draft is not None else None, **features)
            if any(features.values())
            else nullcontext()
        )
        per_turn = dict(generation_options)
        if turbo:
            caches = turbo_caches(model, float(turbo))
            if draft is not None:
                from mlx_lm.models.cache import make_prompt_cache

                caches += make_prompt_cache(draft)
            per_turn["prompt_cache"] = caches
        with context:
            yield from stream_generate(
                model,
                tokenizer,
                tokens,
                max_tokens=maximum,
                sampler=sampler,
                logits_processors=processors,
                **per_turn,
            )
        return
    import threading
    from types import SimpleNamespace

    cancel = threading.Event()

    class Stop(StoppingCriteria):
        def __call__(self, *args, **kwargs):
            return cancel.is_set()

    if body.get("seed") is not None:
        torch.manual_seed(int(body["seed"]))
    streamer = TextIteratorStreamer(
        tokenizer, skip_prompt=True, skip_special_tokens=not bool(body.get("tools")), timeout=300
    )
    args = dict(
        max_new_tokens=maximum,
        streamer=streamer,
        stopping_criteria=[Stop()],
        repetition_penalty=body.get("repeat_penalty") or 1.0,
    )
    temperature = float(body.get("temperature", 0.7))
    args["do_sample"] = temperature > 0
    if temperature > 0:
        args.update(temperature=temperature, top_p=body.get("top_p", 1.0), top_k=body.get("top_k", 0))
    result = []

    def run():
        try:
            with torch.inference_mode():
                if prepared is None:
                    data = torch.tensor([tokens], device=device)
                    response = model.generate(input_ids=data, attention_mask=torch.ones_like(data), **args)
                else:
                    response = model.generate(**prepared, **args)
                result.append(response.shape[-1] - len(tokens))
        except Exception:
            streamer.end()

    worker = threading.Thread(target=run)
    worker.start()
    try:
        for n, fragment in enumerate(streamer, 1):
            yield SimpleNamespace(text=fragment, generation_tokens=n, finish_reason=None)
    finally:
        cancel.set()
        worker.join()
    if not result:
        raise ValueError("Generation failed")
    yield SimpleNamespace(
        text="", generation_tokens=result[0], finish_reason="length" if result[0] >= maximum else "stop"
    )


class Worker(BaseHTTPRequestHandler):
    timeout = 10

    def log_message(self, *args):
        pass

    def authorized(self):
        return hmac.compare_digest(
            self.headers.get("Authorization", "").encode(), ("Bearer " + secret).encode()
        )

    def reply(self, value, status=200):
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(json.dumps(value).encode())

    def do_GET(self):
        if not self.authorized():
            return self.reply({}, 401)
        if self.path == "/health":
            return self.reply({"status": "ok"})
        if self.path == "/v1/models":
            return self.reply({"data": [{"id": alias}]})
        self.reply({}, 404)

    def event(self, obj):
        self.wfile.write(b"data: " + json.dumps(obj).encode() + b"\n\n")

    def do_POST(self):
        if not self.authorized():
            return self.reply({}, 401)
        self.streaming = False
        try:
            length = int(self.headers["Content-Length"])
            if not 0 < length <= 128 << 20:
                return self.reply({}, 413)
            body = json.loads(self.rfile.read(length))
            if self.path == "/apply-template":
                return self.reply({"prompt": prompt(body)[0]})
            if self.path == "/count":
                return self.reply({"count": len(inputs(body)[0])})
            if self.path == "/tokenize":
                return self.reply({"tokens": tokenizer.encode(body["content"], add_special_tokens=False)})
            if self.path != "/v1/chat/completions" or body.get("model") != alias:
                return self.reply({}, 404)
            self.chat(body)
        except (ConnectionError, TimeoutError):
            return
        except Exception:
            error = {
                "error": {
                    "message": "Local inference failed. Check text, template and sampling parameters.",
                    "type": "invalid_request_error",
                }
            }
            if self.streaming:
                self.event(error)
            else:
                self.reply(error, 400)

    def chat(self, body):
        tokens, rendered, prepared = inputs(body)
        remaining = int(limit) - len(tokens)
        maximum = min(remaining, int(body.get("max_tokens", remaining)))
        if maximum < 1:
            return self.reply(
                {"error": {"message": "Context window exhausted", "code": "context_length_exceeded"}}, 400
            )
        if (body.get("response_format") or {}).get("type", "text") != "text":
            return self.reply({"error": {"message": "Only plain text supported"}}, 400)
        stops = body.get("stop") or []
        if isinstance(stops, str):
            stops = [stops]
        tail = max([len(s) - 1 for s in stops] + [0])
        base = dict(id="chatcmpl-" + secrets.token_hex(12), model=alias, created=int(time.time()))
        if body.get("stream"):
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.end_headers()
            self.streaming = True
            base["object"] = "chat.completion.chunk"
            self.event(dict(base, choices=[dict(index=0, delta={"role": "assistant"}, finish_reason=None)]))
        # Private chat telemetry only. Sample decode gaps from the first token,
        # but keep mlx-lm's own generation_tps as the final rate.
        timed = self.streaming and body.get("timings_per_token") is True
        first = None
        text = pending = ""
        for r in generate(body, tokens, maximum, rendered, prepared):
            # The parent closes its upstream socket on cancellation, including non-streaming turns.
            if select.select([self.connection], [], [], 0)[0]:
                return
            if timed:
                now = time.perf_counter()
                if first is None:
                    first, first_count, last = now, r.generation_tokens, now
                elif now - last >= 0.25 and r.generation_tokens > first_count:
                    self.event(
                        dict(
                            type="generation_progress",
                            phase="decode",
                            tokens=r.generation_tokens,
                            tok_per_s=(r.generation_tokens - first_count) / (now - first),
                        )
                    )
                    last = now
            pending += r.text
            match = min((pending.index(s) for s in stops if s in pending), default=-1)
            finish = r.finish_reason
            if match >= 0:
                pending, finish = pending[:match], "stop"
            cut = len(pending) if finish else max(0, len(pending) - tail)
            piece, pending = pending[:cut], pending[cut:]
            if self.streaming:
                if piece or finish:
                    self.event(
                        dict(base, choices=[dict(index=0, delta={"content": piece}, finish_reason=finish)])
                    )
            else:
                text += piece
            if finish:
                break
        if body.get("tools") and engine == "transformers" and not self.streaming:
            for special in [
                getattr(tokenizer, "eos_token", None),
                getattr(tokenizer, "pad_token", None),
                "<|eot_id|>",
                "<|im_end|>",
            ]:
                if special:
                    text = text.rstrip().removesuffix(special)
        usage = dict(
            prompt_tokens=len(tokens),
            completion_tokens=r.generation_tokens,
            total_tokens=len(tokens) + r.generation_tokens,
        )
        if self.streaming:
            if body.get("stream_options", {}).get("include_usage"):
                final = dict(base, choices=[], usage=usage)
                rate = getattr(r, "generation_tps", None)
                if timed and isinstance(rate, (float, int)) and math.isfinite(rate) and rate > 0:
                    ms = 1000 * r.generation_tokens / rate
                    if math.isfinite(ms) and ms > 0:
                        final["timings"] = dict(
                            predicted_n=r.generation_tokens, predicted_ms=ms, predicted_per_second=rate
                        )
                prompt_rate = getattr(r, "prompt_tps", None)
                prompt_n = getattr(r, "prompt_tokens", None)
                if (
                    timed
                    and isinstance(prompt_rate, (float, int))
                    and math.isfinite(prompt_rate)
                    and prompt_rate > 0
                    and isinstance(prompt_n, int)
                    and prompt_n > 0
                ):
                    prompt_ms = 1000 * prompt_n / prompt_rate
                    if math.isfinite(prompt_ms) and prompt_ms > 0:
                        final.setdefault("timings", {}).update(
                            prompt_n=prompt_n, prompt_ms=prompt_ms, prompt_per_second=prompt_rate
                        )
                self.event(final)
            self.wfile.write(b"data: [DONE]\n\n")
        else:
            self.reply(
                dict(
                    base,
                    object="chat.completion",
                    usage=usage,
                    choices=[
                        dict(index=0, message={"role": "assistant", "content": text}, finish_reason=finish)
                    ],
                )
            )


HTTPServer(("127.0.0.1", int(port)), Worker).serve_forever()
