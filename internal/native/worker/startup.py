"""Isolated optional import checks. No model loads or network requests."""

import json
import sys


def report(module, status):
    print("BQ_WARM\t" + json.dumps([module, status]), flush=True)


def prepare(name):
    if name == "hardware":
        import torch

        torch.cuda.is_available()
        if hasattr(torch, "xpu"):
            torch.xpu.is_available()
        if hasattr(torch.backends, "mps"):
            torch.backends.mps.is_available()
    elif name == "text":
        from transformers import AutoModelForCausalLM, AutoTokenizer

        return AutoModelForCausalLM, AutoTokenizer
    elif name == "datasets":
        from datasets import Dataset, load_dataset

        return Dataset, load_dataset
    elif name == "media":
        from diffusers import DiffusionPipeline

        return DiffusionPipeline
    elif name == "quantization":
        from diffusers import BitsAndBytesConfig
        from diffusers.utils import is_bitsandbytes_available

        if not is_bitsandbytes_available():
            raise ImportError("bitsandbytes")
        return BitsAndBytesConfig


def main():
    for name in json.load(sys.stdin):
        report(name, "running")
        try:
            prepare(name)
        except ImportError:
            report(name, "missing")
        except Exception:
            report(name, "failed")
        else:
            report(name, "ready")


if __name__ == "__main__":
    main()
