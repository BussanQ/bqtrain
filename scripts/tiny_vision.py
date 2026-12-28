"""Convert a tiny, synthetic LLaVA configuration into a random MLX fixture."""

import json
import shutil
import sys
from pathlib import Path

from mlx import core as mx
from mlx.utils import tree_flatten
from mlx_vlm.models.llava import Model, ModelConfig, TextConfig, VisionConfig


def prepare(source):
    dest = source.parent / "vision-mlx"
    dest.mkdir()
    for name in [
        "config.json",
        "chat_template.jinja",
        "processor_config.json",
        "tokenizer.json",
        "tokenizer_config.json",
        "generation_config.json",
    ]:
        shutil.copy(source / name, dest / name)
    raw = json.loads((dest / "config.json").read_text())
    cfg = ModelConfig.from_dict(
        {
            **raw,
            "text_config": TextConfig.from_dict(raw["text_config"]),
            "vision_config": VisionConfig.from_dict(raw["vision_config"]),
        }
    )
    mx.random.seed(412)
    model = Model(cfg)
    mx.save_safetensors(
        str(dest / "model.safetensors"), dict(tree_flatten(model.parameters())), metadata={"format": "mlx"}
    )


if __name__ == "__main__":
    prepare(Path(sys.argv[1]))
