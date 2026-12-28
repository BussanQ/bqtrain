"""Offline checks of diffusion training inputs using random, tiny Diffusers transformers.

The text vectors and joint token layouts are fixtures. The transformer forward,
PEFT injection, flow losses and gradients are computed by the installed libraries.
"""

import sys
from pathlib import Path
from types import SimpleNamespace as NS

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "internal" / "native" / "worker"))

import diffusers as d
import torch
from flow_models import LTX, MINIMAX, advanced_loss, prepare_flow
from peft import LoraConfig, inject_adapter_in_model


class InputFixture:
    def __init__(self, family, network):
        self.family = family
        self.transformer = network
        self.scheduler = NS(config=NS(shift=1.0, num_train_timesteps=1000), sigmas=torch.linspace(1, 0, 7))
        self.patch_size = (1, 2, 2)
        self.transformer_temporal_patch_size = 1
        self.transformer_spatial_patch_size = 1
        self._pack_latents = d.LTX2Pipeline._pack_latents
        if family.startswith("qwen-image"):
            self._pack_latents = (
                d.QwenImage21Pipeline if family.endswith("2.1") else d.QwenImagePipeline
            )._pack_latents
        if family == "krea-2":
            self.patch_size = 2
            self._pack_latents = lambda *a: d.Krea2Pipeline._pack_latents(self, *a)
            self.prepare_position_ids = d.Krea2Pipeline.prepare_position_ids
        if family == "flux.2-dev":
            self._prepare_latent_ids = d.Flux2Pipeline._prepare_latent_ids

    def encode_prompt(self, prompt, device):
        text = torch.randn(1, 4, 16)
        mask = torch.ones(1, 4, dtype=torch.bool)
        if self.family == "krea-2":
            text = torch.randn(1, 4, 2, 16)
        if self.family == "flux.2-dev":
            return text, torch.zeros(1, 4, 4)
        return text, mask, torch.zeros_like(mask)

    def __call__(self, **kwargs):
        values = dict(encoder_hidden_states=torch.randn(1, 4, 16), return_dict=False, timestep=torch.ones(1))
        if self.family in LTX:
            values.update(
                hidden_states=torch.randn(1, 8, 4),
                audio_hidden_states=torch.randn(1, 4, 4),
                audio_encoder_hidden_states=torch.randn(1, 4, 16),
                num_frames=2,
                height=2,
                width=2,
                audio_num_frames=4,
                fps=24,
                sigma=torch.ones(1),
            )
        elif self.family in MINIMAX:
            values.update(hidden_states=torch.randn(1, 4, 16), text_indices=torch.arange(4))
            size = 8
            if self.family == "minimax-h3":
                size += 2
                values.update(
                    audio_hidden_states=torch.randn(1, 2, 4),
                    audio_indices=torch.arange(8, 10),
                    video_indices=torch.arange(4, 8),
                )
            else:
                values.update(image_indices=torch.arange(4, 8), pdd_step_index=0)
            values.update(
                timestep_indices=torch.zeros(size, dtype=torch.long),
                position_ids=torch.zeros(size, 3),
                token_tags=torch.tensor([0] * 4 + [1] * 4 + [2] * (size - 8)),
            )
        else:
            values.update(
                hidden_states=torch.randn(1, 16, 16), img_ids=torch.zeros(16, 4), txt_ids=torch.zeros(4, 4)
            )
        return self.transformer(**values)


def fixture(family):
    base = dict(num_layers=1, num_attention_heads=2, attention_head_dim=16)
    image = torch.randn(1, 4, 1, 4, 4)
    if family == "flux.2-dev":
        return d.Flux2Transformer2DModel(
            **base,
            in_channels=16,
            out_channels=16,
            num_single_layers=1,
            joint_attention_dim=16,
            timestep_guidance_channels=32,
            axes_dims_rope=(4, 4, 4, 4),
        ), torch.randn(1, 16, 4, 4)
    if family == "flux.3-klein-base":
        return d.Flux3Transformer2DModel(
            **base,
            in_channels=16,
            cond_in_channels=16,
            num_single_layers=1,
            joint_attention_dim=16,
            timestep_channels=32,
            axes_dims_rope=(4, 4, 4, 4),
        ), torch.randn(1, 16, 4, 4)
    if family == "qwen-image":
        return d.QwenImageTransformer2DModel(
            **base, in_channels=16, out_channels=4, joint_attention_dim=16, axes_dims_rope=(4, 6, 6)
        ), image
    if family == "qwen-image-2.1":
        return d.QwenImage21Transformer2DModel(
            **base, in_channels=4, out_channels=4, context_in_dim=16, axes_dims_rope=(4, 6, 6)
        ), image
    if family == "krea-2":
        return d.Krea2Transformer2DModel(
            **base,
            in_channels=16,
            num_key_value_heads=2,
            intermediate_size=32,
            timestep_embed_dim=32,
            text_hidden_dim=16,
            num_text_layers=2,
            text_num_attention_heads=2,
            text_num_key_value_heads=2,
            text_intermediate_size=32,
            num_layerwise_text_blocks=1,
            num_refiner_text_blocks=1,
            axes_dims_rope=(4, 6, 6),
        ), image
    if family in LTX:
        return d.LTX2VideoTransformer3DModel(
            **base,
            in_channels=4,
            out_channels=4,
            cross_attention_dim=32,
            audio_in_channels=4,
            audio_out_channels=4,
            audio_num_attention_heads=2,
            audio_attention_head_dim=16,
            audio_cross_attention_dim=32,
            caption_channels=16,
        ), torch.randn(1, 4, 2, 2, 2)
    if family in MINIMAX:
        args = dict(
            **base,
            hidden_size=32,
            num_refiner_layers=1,
            ffn_dim=64,
            in_channels=4,
            text_dim=16,
            freq_dim=16,
            time_embed_hidden_dim=32,
            time_embed_dim=16,
            rope_freq_dim=2,
        )
        if family == "minimax-h3":
            return d.MiniMaxH3Transformer3DModel(**args, audio_in_channels=4), image
        return d.MiniMaxH3ImageTransformer2DModel(**args), image.squeeze(2)
    raise KeyError(family)


def check(family):
    network, z = fixture(family)
    network.requires_grad_(False)
    config = LoraConfig(r=2, target_modules=["to_q", "to_v", "to_out.0"])
    inject_adapter_in_model(config, network)
    pipe = InputFixture(family, network)
    data = prepare_flow(pipe, family, "blue", "cpu", z, (64, 64), 9 if family in LTX else 0, torch.float32)
    loss = advanced_loss(dict(model_family=family), pipe, data)
    loss.backward()
    norm = sum(float(p.grad.abs().sum()) for p in network.parameters() if p.grad is not None)
    assert torch.isfinite(loss) and norm > 0, (family, loss, norm)
    print(family, "loss", round(loss.item(), 6), "grad", round(norm, 6))


if __name__ == "__main__":
    import unittest

    class Flow(unittest.TestCase):
        def test_flow(self):
            torch.manual_seed(42)
            for name in (
                "flux.2-dev",
                "flux.3-klein-base",
                "qwen-image",
                "qwen-image-2.1",
                "krea-2",
                "minimax-h3-image",
                "minimax-h3",
                "ltx-2",
                "ltx-2.5",
            ):
                with self.subTest(model=name):
                    check(name)

    unittest.main()
