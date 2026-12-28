import json
import sys
from pathlib import Path

import torch
from diffusers import (
    AutoencoderKL,
    DDPMScheduler,
    StableDiffusionPipeline,
    UNet2DConditionModel,
)
from PIL import Image
from transformers import CLIPTextConfig, CLIPTextModel, CLIPTokenizer

out = Path(sys.argv[1])
out.mkdir(exist_ok=True, parents=True)
torch.manual_seed(1)
vae = AutoencoderKL(
    in_channels=3,
    out_channels=3,
    latent_channels=4,
    block_out_channels=(8, 16, 16, 16),
    down_block_types=("DownEncoderBlock2D",) * 4,
    up_block_types=("UpDecoderBlock2D",) * 4,
    sample_size=64,
    norm_num_groups=4,
)
unet = UNet2DConditionModel(
    sample_size=8,
    in_channels=4,
    out_channels=4,
    layers_per_block=1,
    block_out_channels=(16, 32),
    down_block_types=("DownBlock2D", "CrossAttnDownBlock2D"),
    up_block_types=("CrossAttnUpBlock2D", "UpBlock2D"),
    cross_attention_dim=16,
    norm_num_groups=4,
    attention_head_dim=4,
)
text = CLIPTextModel(
    CLIPTextConfig(
        vocab_size=4,
        hidden_size=16,
        intermediate_size=32,
        num_attention_heads=2,
        num_hidden_layers=1,
        max_position_embeddings=16,
        bos_token_id=0,
        eos_token_id=1,
        pad_token_id=1,
    )
)
vocab = {"<|startoftext|>": 0, "<|endoftext|>": 1, "a</w>": 2, "b</w>": 3}
(out / "vocab.json").write_text(json.dumps(vocab))
(out / "merges.txt").write_text("#version: 0.2\n")
tok = CLIPTokenizer(vocab=str(out / "vocab.json"), merges=str(out / "merges.txt"), model_max_length=16)
pipe = StableDiffusionPipeline(
    vae=vae,
    unet=unet,
    text_encoder=text,
    tokenizer=tok,
    scheduler=DDPMScheduler(num_train_timesteps=100),
    safety_checker=None,
    feature_extractor=None,
    requires_safety_checker=False,
)
pipe.save_pretrained(out)
if "control" in sys.argv[2:]:
    from diffusers import ControlNetModel

    control = ControlNetModel.from_unet(unet, conditioning_embedding_out_channels=(4, 8, 8, 16))
    for layer in [
        *control.controlnet_down_blocks,
        control.controlnet_mid_block,
        control.controlnet_cond_embedding.conv_out,
    ]:
        torch.nn.init.normal_(layer.weight, std=0.12)
    control.save_pretrained(out / "controlnet")
    from safetensors.torch import save_file

    save_file(
        {"clip_l": torch.randn(2, 16), "clip_g": torch.randn(2, 16)}, str(out / "tiny-vector.safetensors")
    )
data = out / "samples"
data.mkdir(exist_ok=True)
Image.new("RGB", (112, 64), "#396ac6").save(data / "a.png")
Image.new("RGB", (64, 112), "#cc6953").save(data / "b.png")
(data / "b.txt").write_text("red")
(data / "a.txt").write_text("a")

# SDXL's second encoder supplies pooled text, projected together with time IDs.
from diffusers import StableDiffusionXLPipeline
from transformers import CLIPTextModelWithProjection

xl_unet = UNet2DConditionModel(
    sample_size=8,
    in_channels=4,
    out_channels=4,
    layers_per_block=1,
    block_out_channels=(16, 32),
    down_block_types=("DownBlock2D", "CrossAttnDownBlock2D"),
    up_block_types=("CrossAttnUpBlock2D", "UpBlock2D"),
    cross_attention_dim=32,
    norm_num_groups=4,
    attention_head_dim=4,
    addition_embed_type="text_time",
    addition_time_embed_dim=8,
    projection_class_embeddings_input_dim=64,
)
text.config.projection_dim = 16
xl = StableDiffusionXLPipeline(
    vae=vae,
    unet=xl_unet,
    text_encoder=text,
    text_encoder_2=CLIPTextModelWithProjection(text.config),
    tokenizer=tok,
    tokenizer_2=tok,
    scheduler=DDPMScheduler(num_train_timesteps=100),
    add_watermarker=False,
)
xl.save_pretrained(out / "xl")
