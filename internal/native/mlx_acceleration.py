"""MLX execution primitives for the private, Go-planned text worker."""


class PagedWeights:
    """Keep a prefix in RAM and gather only the routed rows from the mapped suffix."""

    def __init__(self, root, plan, layer):
        import numpy as np

        self.keep = plan["keep"]
        self.fields = {}
        dtypes = {"U32": "<u4", "BF16": "<u2", "F16": "<f2", "F32": "<f4", "U8": "u1"}
        for key, spec in plan["fields"].items():
            filename = spec["file"]
            shape = tuple(spec["shape"])
            if (root / filename).parent != root or tuple(layer[key].shape) != shape:
                raise ValueError("Checkpoint changed or MLX transformed the projected weight")
            dtype = np.dtype(dtypes[spec["dtype"]])
            if spec.get("stride"):
                stride = spec["stride"]
                row = shape[1] * shape[2] * dtype.itemsize
                if stride != 2 * row:
                    raise ValueError("Invalid fused expert stride")
                view = np.memmap(
                    root / filename,
                    mode="r",
                    dtype=np.uint8,
                    offset=spec["offset"],
                    shape=((shape[0] - 1) * stride + row,),
                )
                mapped = np.ndarray(
                    shape, dtype, buffer=view, strides=(stride, shape[2] * dtype.itemsize, dtype.itemsize)
                )
            else:
                mapped = np.memmap(root / filename, mode="r", dtype=dtype, offset=spec["offset"], shape=shape)
            self.fields[key] = (
                mapped[: self.keep].copy(),
                mapped[self.keep :],
                spec["dtype"],
                layer[key].dtype,
            )
        for field in ("weight", "scales", "biases", "bias"):
            if layer.get(field) is not None and field not in self.fields:
                raise ValueError("Incomplete MLX weight group")

    def select(self, ids):
        import numpy as np

        unique, reverse = np.unique(ids, return_inverse=True)
        first, rest, *_ = self.fields["weight"]
        if unique.size and (unique[0] < 0 or unique[-1] >= len(first) + len(rest)):
            raise ValueError("Invalid embedding or expert index")
        split = np.searchsorted(unique, self.keep)
        data = {}
        for key, (hot, cold, encoding, dtype) in self.fields.items():
            values = np.empty((unique.size, *hot.shape[1:]), dtype=hot.dtype)
            if split:
                values[:split] = hot[unique[:split]]
            if split < unique.size:
                values[split:] = cold[unique[split:].astype(np.int64) - self.keep]
            data[key] = (values, encoding, dtype)
        return data, reverse.reshape(ids.shape).astype(np.uint32)


def paged_module(root, plan, original):
    import numpy as np
    import mlx.core as mx
    import mlx.nn as nn
    from mlx_lm.models.switch_layers import SwitchLinear, QuantizedSwitchLinear

    embedding = plan["kind"] == "ple"
    classes = (nn.Embedding, nn.QuantizedEmbedding) if embedding else (SwitchLinear, QuantizedSwitchLinear)
    if type(original) not in classes or getattr(original, "global_scale", None) is not None:
        raise ValueError("Unsupported MLX layer for paged reads")

    class Paged(nn.Module):
        def __init__(self, original):
            super().__init__()
            self.table = PagedWeights(root, plan, original)
            if hasattr(original, "bits"):
                self.bits, self.group_size, self.mode = original.bits, original.group_size, original.mode

        def __call__(self, x, indices=None, sorted_indices=False):
            data, inverse = self.table.select(np.asarray(x if embedding else indices))
            ids = mx.array(inverse)
            parts = {}
            for key, (values, encoding, dtype) in data.items():
                arr = mx.array(values)
                if encoding == "BF16":
                    arr = arr.view(mx.bfloat16)
                parts[key] = arr.astype(dtype)
            w = parts["weight"]
            if "scales" in parts:
                params = dict(group_size=self.group_size, bits=self.bits, mode=self.mode)
                if embedding:
                    return mx.dequantize(w, parts["scales"], parts.get("biases"), **params)[ids]
                y = mx.gather_qmm(
                    x,
                    w,
                    parts["scales"],
                    parts.get("biases"),
                    rhs_indices=ids,
                    transpose=True,
                    sorted_indices=sorted_indices,
                    **params,
                )
            elif embedding:
                return w[ids]
            else:
                y = mx.gather_mm(x, w.swapaxes(-1, -2), rhs_indices=ids, sorted_indices=sorted_indices)
            if "bias" in parts:
                y = y + mx.expand_dims(parts["bias"][ids], -2)
            # Bound the lifetime of the transient expert bank to this projection.
            mx.eval(y)
            return y

    return Paged(original)


def ane_mlp(layer, block):
    """Compile a fixed-size SwiGLU block. Core ML chooses CPU or Neural Engine."""
    import coremltools as ct
    import numpy as np
    import mlx.core as mx
    from coremltools.converters.mil import Builder as mb

    gate, up, down = [
        np.asarray(p.weight.astype(mx.float16)) for p in (layer.gate_proj, layer.up_proj, layer.down_proj)
    ]
    if not all(np.isfinite(w).all() for w in (gate, up, down)):
        raise ValueError("ANE projections must fit float16")

    @mb.program(input_specs=[mb.TensorSpec(shape=(1, block, gate.shape[1]))], opset_version=ct.target.macOS13)
    def ffn(x):
        g = mb.linear(x=x, weight=gate.astype(np.float32))
        u = mb.linear(x=x, weight=up.astype(np.float32))
        h = mb.mul(x=mb.mul(x=g, y=mb.sigmoid(x=g)), y=u)
        return mb.linear(x=h, weight=down.astype(np.float32), name="projected")

    graph = ct.convert(
        ffn,
        source="milinternal",
        convert_to="mlprogram",
        minimum_deployment_target=ct.target.macOS13,
        compute_units=ct.ComputeUnit.CPU_AND_NE,
        compute_precision=ct.precision.FLOAT16,
    )
    output = graph.get_spec().description.output[0].name

    def project(x):
        values = np.asarray(x.astype(mx.float32))
        projected = graph.predict({"x": values})[output]
        return mx.array(projected).astype(x.dtype)

    return project


def configure_acceleration(model, root, plan):
    import mlx.nn as nn

    modules = dict(model.named_modules())

    def replace(name, value):
        parent, key = name.rsplit(".", 1)
        modules[parent][key] = value

    for name, bank in plan.get("banks", {}).items():
        if name not in modules:
            # Gemma's multimodal wrapper normalizes its language model prefix.
            if ".layers." in name:
                suffix = name[name.index(".layers.") :]
            elif bank["kind"] == "ple":
                suffix = ".embed_tokens_per_layer"
            else:
                raise ValueError("Unsupported expert path")
            matches = [k for k in modules if k.endswith(suffix)]
            if len(matches) != 1:
                raise ValueError("Cannot identify the requested MLX weight group")
            name = matches[0]
        replace(name, paged_module(root, bank, modules[name]))

    mode = plan.get("prefill")
    block = plan.get("block", 0)

    class PromptProjection(nn.Module):
        def __init__(self, layer):
            super().__init__()
            self.decode = layer
            if mode == "int8":
                self.prompt = nn.QuantizedLinear.from_linear(layer, group_size=64, bits=8)
            else:
                self.prompt = ane_mlp(layer, block)

        def __call__(self, x):
            # Never change single-token decode or the draft verification pass.
            if x.ndim == 3 and x.shape[0] == 1:
                if mode == "ane" and x.shape[1] == block:
                    return self.prompt(x)
                if mode == "int8" and x.shape[1] >= 32:
                    return self.prompt(x)
            return self.decode(x)

    if mode:
        changed = 0
        for name, layer in modules.items():
            if ".layers." not in name:
                continue
            if mode == "int8":
                if not (
                    name.endswith("_proj") and type(layer) is nn.Linear and layer.weight.shape[1] % 64 == 0
                ):
                    continue
            else:
                if not name.endswith(".mlp") or type(layer).__module__.split(".")[-1] not in (
                    "llama",
                    "qwen2",
                    "qwen3",
                ):
                    continue
                if any(
                    type(getattr(layer, k)) is not nn.Linear or "bias" in getattr(layer, k)
                    for k in ("gate_proj", "up_proj", "down_proj")
                ):
                    continue
            replace(name, PromptProjection(layer))
            changed += 1
        if not changed:
            raise ValueError("No compatible prefill projections in loaded MLX model")
    model.eval()


def verify_round(draft, target):
    import os
    import struct

    n = len(draft)
    packet = struct.pack("<B" + "I" * (2 * n + 1), n, *draft, *target)
    if os.write(3, packet) != len(packet):
        raise RuntimeError("Failed to submit verification block")
    answer = os.read(4, 4)
    if len(answer) != 4:
        raise RuntimeError("Verification controller disconnected")
    return tuple(answer)


def fast_stream(model, tokenizer, tokens, maximum, sampler, processors, greedy, params):
    """Predict draft blocks on device, evaluate target once, commit via the Go controller."""
    import time
    from types import SimpleNamespace
    import mlx.core as mx
    from mlx_lm.models.cache import make_prompt_cache, trim_prompt_cache, can_trim_prompt_cache
    from mlx_lm.generate import maybe_quantize_kv_cache

    draft = params["draft_model"]
    if "prompt_cache" in params:
        boundary = len(model.layers)
        main_cache, draft_cache = params["prompt_cache"][:boundary], params["prompt_cache"][boundary:]
    else:
        main_cache, draft_cache = make_prompt_cache(model), make_prompt_cache(draft)
    if not all(can_trim_prompt_cache(c) for c in (main_cache, draft_cache)):
        raise ValueError("Fast verification requires trimmable KV caches")

    def forward(net, cache, ids):
        logits = net(ids[None], cache=cache)
        if params.get("kv_bits"):
            maybe_quantize_kv_cache(cache, 0, params["kv_group_size"], params["kv_bits"])
        return logits[0]

    started = time.perf_counter()
    for net, cache in ((draft, draft_cache), (model, main_cache)):
        block = params.get("prefill_step_size", 512)
        for pos in range(0, len(tokens) - 1, block):
            forward(net, cache, mx.array(tokens[pos : min(pos + block, len(tokens) - 1)], mx.uint32))
            mx.eval([c.state for c in cache])
    emitted = 0
    text = tokenizer.detokenizer
    depth = params["num_draft_tokens"]
    history = list(tokens)
    draft_input = [tokens[-1]]
    first = None

    while emitted < maximum:
        n = min(depth, maximum - emitted)
        ids = mx.array(draft_input, mx.uint32)
        guesses = []
        for _ in range(n):
            # No draft log-probability normalization or host sync per token.
            ids = mx.argmax(forward(draft, draft_cache, ids)[-1:], axis=-1)
            guesses.append(ids)
        proposed = mx.concatenate(guesses)
        inputs = mx.concatenate([mx.array(history[-1:], mx.uint32), proposed])
        logits = forward(model, main_cache, inputs)
        if processors:
            # Only preceding tokens can affect the row for each candidate.
            previous = mx.concatenate([mx.array(history[-20:], mx.uint32), proposed])
            rows = []
            for i in range(n + 1):
                row = logits[i : i + 1]
                for processor in processors:
                    row = processor(previous[: len(previous) - n + i], row)
                rows.append(row)
            logits = mx.concatenate(rows)
        chosen = (
            mx.argmax(logits, axis=-1)
            if greedy
            else sampler(logits - mx.logsumexp(logits, axis=-1, keepdims=True))
        )
        pair = mx.concatenate([proposed, chosen]).tolist()
        target = pair[n:]
        accepted, trim_main, trim_draft, depth = verify_round(pair[:n], target)
        for cache, count in ((main_cache, trim_main), (draft_cache, trim_draft)):
            if count and trim_prompt_cache(cache, count) != count:
                raise ValueError("MLX could not rewind speculative cache")
        draft_input = target[max(0, accepted - 1) : accepted + 1] if accepted == n else [target[accepted]]
        for token in target[: accepted + 1]:
            history.append(token)
            emitted += 1
            first = first or time.perf_counter()
            stop = token in tokenizer.eos_token_ids
            if not stop:
                text.add_token(token)
            done = stop or emitted == maximum
            if done:
                text.finalize()
            yield SimpleNamespace(
                text=text.last_segment,
                generation_tokens=emitted,
                prompt_tokens=len(tokens),
                prompt_tps=len(tokens) / max(first - started, 1e-9),
                generation_tps=(emitted - 1) / max(time.perf_counter() - first, 1e-9)
                if emitted > 1
                else None,
                finish_reason=("stop" if stop else "length") if done else None,
            )
            if done:
                return
