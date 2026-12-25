"""Create disposable zero weights for Splash integration tests on APFS.

Only fetch public tokenizer/config files and exact, pinned header byte ranges.
No model Python, credentials, installation or Hub cache. Never train with these
files, distribute them or copy them to a filesystem without sparse support.
"""

import argparse
import hashlib
from pathlib import Path
import subprocess


TARGET = "mlx-community/Qwen3.8-27B-4bit/resolve/b935172e4bb5dcd0543774a34748fb92422e3027"
DRAFT = "incoai/Qwen3.8-27B-DFlash2/resolve/015e795645c74b1a0eeef3b570031fb62e769bc5"
GGUF = "unsloth/Qwen3.8-27B-GGUF/resolve/4af51b3542f775b0a8e4b310bfb3f17e01c306c9"


def write(directory, source, filename, count, digest, logical_size=None):
    # Refuse full-file responses to Range requests. The upper bound also
    # protects against servers reporting a wrong or missing Content-Length.
    command = ["curl", "-q", "-fsSL", "--proto", "=https", "--max-time", "90",
               "--retry", "2", "--max-filesize", str(max(count, 65536))]
    if logical_size:
        command += ["--range", f"0-{count - 1}"]
    command.append(f"https://huggingface.co/{source}/{filename}")
    with subprocess.Popen(command, stdout=subprocess.PIPE) as child:
        data = child.stdout.read(count + 1)
        if len(data) != count or hashlib.sha256(data).hexdigest() != digest:
            child.kill()
            raise ValueError(f"Unexpected response for {filename}")
        if child.wait():
            raise ValueError(f"Download failed for {filename}")
    with (directory / filename).open("xb") as out:
        out.write(data)
        if logical_size:
            out.truncate(logical_size)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("destination", type=Path, help="New directory on APFS")
    parser.add_argument("--gguf", action="store_true", help="Also create the GGUF fixture")
    args = parser.parse_args()
    root = args.destination
    root.mkdir(mode=0o700)
    target, draft = root / "Qwen3.8-27B-MLX-test", root / "draft"
    target.mkdir()
    draft.mkdir()
    write(target, TARGET, "chat_template.jinja", 8952,
          "c3cf9e34abf4f9e36c2d72165aa9c132d3e2a725b6c2586aaa3a8af9d7a81041")
    write(target, TARGET, "config.json", 4932,
          "14b65a0ee06517060a6bbd979bb1a8ff54e7b304b1a1f01d54344b88b8285e85")
    write(target, TARGET, "generation_config.json", 202,
          "e70c136c1b78ddc1fb0905bac8e733a4dc448d4f852a5dd75143fffc70be550e")
    write(target, TARGET, "model-00001-of-00003.safetensors", 104662,
          "5455768325c60469d9132adda61063cb15aba6f59d1303228d43e3d26597f990", 5343268662)
    write(target, TARGET, "model-00002-of-00003.safetensors", 94314,
          "56d696f2640c6610f89cf17fd989fc275b78b5284120e1a2194066bf11b1b847", 5354185130)
    write(target, TARGET, "model-00003-of-00003.safetensors", 80133,
          "a82303e28829cd5442336a07af892a889813bf8e06be6f7484fd15dc3d371efb", 5357087557)
    write(target, TARGET, "model.safetensors.index.json", 218281,
          "13b840162b4cb35c66fef7df072f7dbb4717908204364f5e5d9f9655a2758fa8")
    write(target, TARGET, "tokenizer.json", 12809320,
          "0997f410c57a1f4e53b09e4be8f4a172d90edd9564368fb0847030937229b9f3")
    write(target, TARGET, "tokenizer_config.json", 1165,
          "792fa3f0cb88b111e54ef3134c873531008c4df471d108da17903426e308aa7b")
    write(draft, DRAFT, "config.json", 1239,
          "873e3556509b0da06e29654ba00d4944888d4b5e8a33afde25f7eb27d321e980")
    write(draft, DRAFT, "model.safetensors", 8936,
          "d1b1a254d775ba075fbc27e6e4b9de53f9c9b3abe3ac4b51847d07a807d765dc", 3848817896)
    if args.gguf:
        write(root, GGUF, "Qwen3.8-27B-UD-Q4_K_M.gguf", 10996621,
              "87bfc07ec78e06dafa1b1b1e5a598124c04fe3924076b2893ed9d1cc69404004", 16564259744)


if __name__ == "__main__":
    main()
