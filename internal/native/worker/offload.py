"""Optional step summaries. Importing this module never initializes a device."""

import math
import time

_COUNTERS = (
    "copies",
    "copy_ms",
    "copy_bytes",
    "wire_bytes",
    "stall_ms",
    "compute_ms",
    "layers",
    "disk_reads",
    "disk_read_bytes",
    "disk_read_ms",
    "disk_wait_ms",
)
_CAPACITY = (
    "host_bytes",
    "pinned_bytes",
    "pool_bytes",
    "ram_bytes",
    "disk_layers",
    "disk_bytes",
    "prefetch_depth",
    "total_layers",
)
_STATES = frozenset(("gpu", "host", "copying", "held", "disk", "reading"))


def _amount(value):
    return type(value) in (float, int) and 0 <= value < 2**60 and math.isfinite(value)


def _index(value):
    return type(value) is int and 0 <= value < 4096


def _device(obj):
    device = getattr(obj, "home", None) or getattr(obj, "device", None)
    card = getattr(device, "index", None)
    return card if _index(card) else None


def _find(model):
    found = {}
    for module in model.modules() if callable(getattr(model, "modules", None)) else (model,):
        swap = getattr(module, "_unsloth_block_swap", None)
        if swap is not None and hasattr(swap, "indices"):
            found[id(swap)] = swap
            if len(found) == 32:
                break
    return list(found.values())


class OffloadMeter:
    """Read the library counters without resetting them or synchronizing devices."""

    def __init__(self):
        self.swaps = None
        self.last = {}
        self.sent = None
        self.next_report = 0

    def _group(self, swap):
        try:
            raw = swap.stats(reset=False)
            if not isinstance(raw, dict):
                raw = {}
        except Exception:
            # Some library versions only expose the indices.
            raw = {}
        values = {key: raw[key] for key in _CAPACITY if _amount(raw.get(key))}
        for key in ("timing", "auto_depth", "depth_settled"):
            if isinstance(raw.get(key), bool):
                values[key] = raw[key]
        if _index(raw.get("current")):
            values["current"] = raw["current"]
        counters = {k: raw[k] for k in _COUNTERS if _amount(raw.get(k))}
        previous = self.last.get(id(swap), {})
        values["window"] = {
            k: v - previous.get(k, 0) if v >= previous.get(k, 0) else v for k, v in counters.items()
        }
        self.last[id(swap)] = counters
        indexes = raw.get("swapped", getattr(swap, "indices", ()))
        states = raw.get("state", {})
        blocks = getattr(swap, "blocks", ())
        default = _device(swap)
        rows = []
        for i, key in enumerate(indexes):
            if i >= 4096:
                break
            if not _index(key):
                continue
            state = states.get(key, states.get(str(key)))
            card = _device(blocks[i]) if i < len(blocks) else None
            rows.append(
                {
                    "index": key,
                    "device": default if card is None else card,
                    "state": state if state in _STATES else "unknown",
                }
            )
        values["positions"] = rows
        return values

    def sample(self, model, optimizer, step, final=False):
        # An unavailable or changing diagnostic API must never fail a training job.
        try:
            if self.swaps is None:
                self.swaps = _find(model)
            opt = bool(getattr(getattr(optimizer, "optimizer", optimizer), "_unsloth_state_offloader", None))
            groups = [self._group(swap) for swap in self.swaps]
            layers = sum(len(group["positions"]) for group in groups)
            now = time.monotonic()
            if self.sent == (opt, layers) and (not layers or (not final and now < self.next_report)):
                return None
            self.sent = (opt, layers)
            self.next_report = now + 0.25
            return {
                "step": int(step),
                "optimizer": opt,
                "active": bool(opt or layers),
                "layers": layers,
                "groups": groups,
            }
        except Exception:
            return None
