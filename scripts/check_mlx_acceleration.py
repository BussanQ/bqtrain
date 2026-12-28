"""CPU fixture launched by TestMLXWorkerCPU with private verification pipes."""

import sys
import tempfile
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import numpy as np

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "internal/native"))
from mlx_acceleration import PagedWeights, ane_mlp, fast_stream, configure_acceleration, paged_module


def row_bank():
    with tempfile.TemporaryDirectory() as d:
        data = np.arange(64, dtype=np.float16).reshape(8, 4, 2)
        indices = np.array([[7, 0, 2, 7], [3, 4, 7, 1]], dtype=np.uint32)
        file = Path(d) / "model.safetensors"
        file.write_bytes(bytes(32) + data.tobytes())
        fields = {"weight": dict(file=file.name, shape=list(data.shape), offset=32, dtype="F16")}
        for keep in [0, 3, 8]:
            bank = PagedWeights(file.parent, dict(keep=keep, fields=fields), {"weight": data})
            rows, ids = bank.select(indices)
            assert len(rows["weight"][0]) == 6
            np.testing.assert_array_equal(rows["weight"][0][ids], data[indices])
            try:
                bank.select(np.array([8]))
            except ValueError:
                continue
            raise AssertionError("accepted invalid expert")


class Module(dict):
    def eval(self):
        pass


class Linear(Module):
    def __init__(self):
        self.weight = np.eye(64, dtype=np.float16)

    def __call__(self, x):
        return x @ self.weight.T


class Packed:
    @staticmethod
    def from_linear(layer, group_size, bits):
        assert group_size == 64 and bits == 8
        return lambda x: layer(x) + 1


def fused_rows():
    with tempfile.TemporaryDirectory() as d:
        data = np.arange(48, dtype=np.float16).reshape(3, 4, 4)
        ids = np.asarray([2, 1, 0, 1], dtype=np.int32)
        file = Path(d) / "model.safetensors"
        file.write_bytes(data.tobytes())
        for i in [0, 1]:
            half = data[:, i * 2 : i * 2 + 2]
            spec = dict(file=file.name, shape=half.shape, dtype="F16", stride=32, offset=i * 16)
            bank = PagedWeights(file.parent, dict(keep=1, fields={"weight": spec}), {"weight": half})
            rows, inverse = bank.select(ids)
            np.testing.assert_array_equal(rows["weight"][0][inverse], half[ids])


def paged_layers():
    with tempfile.TemporaryDirectory() as folder:
        file = Path(folder) / "model.safetensors"
        ids = np.array([2, 0, 2, 1], dtype=np.uint32)
        for shape, kind in [((3, 4), "ple"), ((3, 2, 4), "expert")]:
            data = np.arange(np.prod(shape), dtype=np.float16).reshape(shape)
            file.write_bytes(data.tobytes())
            spec = dict(file=file.name, shape=shape, dtype="F16", offset=0)
            plan = dict(kind=kind, keep=1, fields={"weight": spec})
            layer = paged_module(file.parent, plan, Module(weight=data))
            if kind == "ple":
                np.testing.assert_array_equal(layer(ids), data[ids])
            else:
                x = np.ones((4, 1, 4), np.float16)
                np.testing.assert_array_equal(layer(x, ids), x @ data[ids].swapaxes(-1, -2))


def prefill():
    layers = Module()
    layers["up_proj"] = Linear()
    model = Module()
    model.named_modules = lambda: [
        ("model.layers.0.mlp", layers),
        ("model.layers.0.mlp.up_proj", layers["up_proj"]),
    ]
    configure_acceleration(model, None, {"prefill": "int8", "block": 512})
    for n in [1, 17, 32, 128]:
        x = np.ones((1, n, 64), np.float16)
        np.testing.assert_array_equal(layers["up_proj"](x), x + int(n >= 32))


def coreml_cpu():
    import coremltools as ct

    convert = ct.convert

    def cpu(*args, **kwargs):
        assert kwargs["compute_units"] == ct.ComputeUnit.CPU_AND_NE
        kwargs["compute_units"] = ct.ComputeUnit.CPU_ONLY
        return convert(*args, **kwargs)

    layer = SimpleNamespace(gate_proj=Linear(), up_proj=Linear(), down_proj=Linear())
    with patch.object(ct, "convert", cpu):
        run = ane_mlp(layer, 128)
        x = np.linspace(-1, 1, 128 * 64, dtype=np.float32).reshape(1, 128, 64)
        np.testing.assert_allclose(run(x), x * x / (1 + np.exp(-x)), atol=0.002)


class Cache(list):
    state = None


def trim(cache, n):
    del cache[0][-n:]
    return n


class Net:
    def __init__(self, misses):
        self.misses = misses
        self.calls = 0

    def __call__(self, ids, cache):
        self.calls += 1
        output = []
        for token in ids[0]:
            cache[0].append(int(token))
            # Subsequent predictions depend on the whole cache, testing rollback.
            count = len(cache[0])
            next_id = (sum(cache[0]) + count + int(count in self.misses)) % 19
            output.append(np.eye(19)[next_id])
        return np.array([output])


class Text:
    def add_token(self, token):
        self.last_segment = str(token)

    def finalize(self):
        pass


def speculate():
    prompt = [2, 3, 4, 1, 2]
    history = prompt.copy()
    for _ in range(23):
        history.append((sum(history) + len(history)) % 19)
    for misses in (set(), {5, 6, 10, 15, 17}, set(range(100))):
        for count in (1, 3, 23):
            net = Net(set())
            result = list(
                fast_stream(
                    net,
                    SimpleNamespace(detokenizer=Text(), eos_token_ids=set()),
                    prompt,
                    count,
                    None,
                    [lambda _history, logits: logits],
                    True,
                    dict(draft_model=Net(misses), num_draft_tokens=4, prefill_step_size=3),
                )
            )
            assert [int(r.text) for r in result] == history[len(prompt) : len(prompt) + count], result
            assert result[-1].finish_reason == "length"
            if not misses and count == 23:
                assert net.calls == 7, net.calls


if __name__ == "__main__":
    # No MLX or device initialization. Verify the real Core ML graph only on CPU.
    from importlib.util import find_spec

    has_coreml = find_spec("coremltools") is not None
    nn = SimpleNamespace(
        Module=Module, Linear=Linear, QuantizedLinear=Packed, Embedding=Module, QuantizedEmbedding=Packed
    )
    mx = SimpleNamespace(
        array=np.array,
        concatenate=np.concatenate,
        gather_mm=lambda x, w, rhs_indices, sorted_indices: x @ w[rhs_indices],
        argmax=np.argmax,
        eval=lambda x: None,
        uint32=np.uint32,
        float16=np.float16,
        float32=np.float32,
    )
    cache = SimpleNamespace(
        make_prompt_cache=lambda _net: [Cache()], trim_prompt_cache=trim, can_trim_prompt_cache=lambda c: True
    )
    if has_coreml:
        import coremltools
    sys.modules.update(
        {
            "mlx": SimpleNamespace(core=mx, nn=nn),
            "mlx.core": mx,
            "mlx.nn": nn,
            "mlx_lm.models.cache": cache,
            "mlx_lm.models.switch_layers": SimpleNamespace(SwitchLinear=Module, QuantizedSwitchLinear=Packed),
            "mlx_lm.generate": SimpleNamespace(maybe_quantize_kv_cache=None),
        },
    )
    row_bank()
    fused_rows()
    paged_layers()
    prefill()
    speculate()
    if has_coreml:
        assert coremltools.ComputeUnit.CPU_ONLY
        coreml_cpu()
        print("Core ML CPU parity passed")
    print("NumPy paging, prefill dispatch and Go verification passed")
