"""One pinned Hub transfer. Go controls the destination and verifies the result."""

import json
import sys
import time
from pathlib import Path
from urllib.parse import urlsplit

from huggingface_hub import get_hf_file_metadata, hf_hub_url
from huggingface_hub.file_download import xet_get
from huggingface_hub.utils import build_hf_headers


class Progress:
    def __init__(self, total):
        self.total = total
        self.n = 0
        self.previous = 0

    def update(self, increment):
        self.n += increment
        now = time.monotonic()
        if now > self.previous + 0.2:
            print(self.n, flush=True)
            self.previous = now

    def set_postfix_str(self, *args, **kwargs):
        pass

    def refresh(self):
        pass


def fetch(config):
    token = config.get("token") or False
    url = hf_hub_url(
        config["repo"],
        config["file"],
        repo_type=config["kind"],
        revision=config["revision"],
        endpoint="https://huggingface.co",
    )
    meta = get_hf_file_metadata(url, token=token, timeout=25)
    if meta.commit_hash != config["revision"] or meta.size != config["size"]:
        raise ValueError("revision or size changed")
    if not meta.xet_file_data:
        print("HTTP", flush=True)
        return
    auth = urlsplit(meta.xet_file_data.refresh_route)
    if auth.scheme != "https" or auth.netloc != "huggingface.co":
        raise ValueError("unexpected Xet authorization origin")
    xet_get(
        incomplete_path=Path.cwd() / "transfer",
        xet_file_data=meta.xet_file_data,
        headers=build_hf_headers(token=token),
        expected_size=meta.size,
        displayed_filename=config["file"],
        _tqdm_bar=Progress(meta.size),
    )
    print("READY", flush=True)


if __name__ == "__main__":
    try:
        fetch(json.load(sys.stdin))
    except Exception:
        # Do not expose connection details, signed URLs or credentials.
        sys.exit(1)
