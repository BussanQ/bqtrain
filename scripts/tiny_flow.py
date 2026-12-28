"""Build offline miniature diffusion-transformer fixtures. No Hub access."""

import sys
from pathlib import Path

import av
import torch
from diffusers import (
    AutoencoderKL,
    AutoencoderKLWan,
    FlowMatchEulerDiscreteScheduler,
    FluxPipeline,
    FluxTransformer2DModel,
    SD3Transformer2DModel,
    StableDiffusion3Pipeline,
    WanPipeline,
    WanTransformer3DModel,
)
from PIL import Image
from tokenizers import Tokenizer, models
from tokenizers.pre_tokenizers import Whitespace
from transformers import (
    CLIPTextConfig,
    CLIPTextModel,
    CLIPTextModelWithProjection,
    PreTrainedTokenizerFast,
    T5Config,
    T5EncoderModel,
    UMT5Config,
    UMT5EncoderModel,
)


def build(root):
    torch.manual_seed(123)
    tokenizer = Tokenizer(
        models.WordLevel(
            {"<pad>": 0, "<s>": 1, "</s>": 2, "<unk>": 3, "blue": 4, "square": 5}, unk_token="<unk>"
        )
    )
    tokenizer.pre_tokenizer = Whitespace()
    tok = PreTrainedTokenizerFast(
        tokenizer_object=tokenizer,
        pad_token="<pad>",
        bos_token="<s>",
        eos_token="</s>",
        unk_token="<unk>",
        model_max_length=16,
    )
    text = dict(vocab_size=6, d_model=16, d_kv=4, d_ff=32, num_layers=1, num_heads=4)
    schedule = FlowMatchEulerDiscreteScheduler(num_train_timesteps=1000)
    video_vae = AutoencoderKLWan(
        base_dim=8,
        z_dim=4,
        dim_mult=[1, 1, 2, 2],
        num_res_blocks=1,
        latents_mean=[0.0] * 4,
        latents_std=[1.0] * 4,
    )
    wan_net = WanTransformer3DModel(
        num_attention_heads=2,
        attention_head_dim=16,
        in_channels=4,
        out_channels=4,
        text_dim=16,
        freq_dim=16,
        ffn_dim=48,
        num_layers=1,
    )
    wan = WanPipeline(
        tokenizer=tok,
        text_encoder=UMT5EncoderModel(UMT5Config(**text)),
        vae=video_vae,
        scheduler=schedule,
        transformer=wan_net,
    )
    wan.save_pretrained(root / "wan")
    clip = CLIPTextConfig(
        vocab_size=6,
        hidden_size=16,
        intermediate_size=32,
        num_attention_heads=2,
        num_hidden_layers=2,
        max_position_embeddings=16,
        bos_token_id=1,
        eos_token_id=2,
        pad_token_id=0,
        projection_dim=16,
    )
    vae = AutoencoderKL(
        in_channels=3,
        out_channels=3,
        latent_channels=4,
        block_out_channels=(8, 16, 16, 16),
        down_block_types=("DownEncoderBlock2D",) * 4,
        up_block_types=("UpDecoderBlock2D",) * 4,
        sample_size=64,
        norm_num_groups=4,
        shift_factor=0.1,
        scaling_factor=0.5,
    )
    t5 = T5EncoderModel(T5Config(**text))
    flux_net = FluxTransformer2DModel(
        in_channels=16,
        out_channels=16,
        num_layers=1,
        num_single_layers=1,
        attention_head_dim=16,
        num_attention_heads=2,
        joint_attention_dim=16,
        pooled_projection_dim=16,
        guidance_embeds=True,
        axes_dims_rope=(4, 6, 6),
    )
    flux = FluxPipeline(schedule, vae, CLIPTextModel(clip), tok, t5, tok, flux_net)
    flux.save_pretrained(root / "flux")
    sd3_net = SD3Transformer2DModel(
        sample_size=8,
        patch_size=2,
        in_channels=4,
        num_layers=2,
        attention_head_dim=16,
        num_attention_heads=2,
        joint_attention_dim=32,
        caption_projection_dim=32,
        pooled_projection_dim=32,
        out_channels=4,
        pos_embed_max_size=16,
    )
    sd3 = StableDiffusion3Pipeline(
        transformer=sd3_net,
        scheduler=schedule,
        vae=vae,
        text_encoder=CLIPTextModelWithProjection(clip),
        text_encoder_2=CLIPTextModelWithProjection(clip),
        text_encoder_3=T5EncoderModel(T5Config(**{**text, "d_model": 32})),
        tokenizer=tok,
        tokenizer_2=tok,
        tokenizer_3=tok,
    )
    sd3.save_pretrained(root / "sd3")
    wan.register_to_config(expand_timesteps=True)
    wan.save_pretrained(root / "wan2.2-ti2v-5b")
    if len(sys.argv) > 2:
        from diffusers import (
            AutoencoderKLFlux2,
            Flux2KleinPipeline,
            Flux2Transformer2DModel,
            ZImagePipeline,
            ZImageTransformer2DModel,
        )
        from transformers import Qwen3ForCausalLM, Qwen3Config

        tok.chat_template = (
            "{{ bos_token }}{% for m in messages %}{{ m['content'] }}{% endfor %}{{ eos_token }}"
        )

        def qwen(layers):
            return Qwen3ForCausalLM(
                Qwen3Config(
                    vocab_size=6,
                    hidden_size=16,
                    intermediate_size=32,
                    num_attention_heads=2,
                    num_key_value_heads=2,
                    head_dim=8,
                    num_hidden_layers=layers,
                    max_position_embeddings=1024,
                    pad_token_id=0,
                    bos_token_id=1,
                    eos_token_id=2,
                )
            )

        flux2 = Flux2KleinPipeline(
            schedule,
            AutoencoderKLFlux2(
                block_out_channels=(8, 16, 16, 16),
                latent_channels=4,
                norm_num_groups=4,
                sample_size=64,
                layers_per_block=1,
            ),
            qwen(27),
            tok,
            Flux2Transformer2DModel(
                in_channels=16,
                out_channels=16,
                num_layers=1,
                num_single_layers=1,
                attention_head_dim=16,
                num_attention_heads=2,
                joint_attention_dim=48,
                timestep_guidance_channels=32,
                axes_dims_rope=(4, 4, 4, 4),
                guidance_embeds=False,
            ),
        )
        flux2.save_pretrained(root / "flux.2-klein")
        z = ZImagePipeline(
            schedule,
            vae,
            qwen(2),
            tok,
            ZImageTransformer2DModel(
                in_channels=4,
                dim=32,
                n_layers=1,
                n_refiner_layers=1,
                n_heads=2,
                n_kv_heads=2,
                cap_feat_dim=16,
                axes_dims=[4, 6, 6],
                axes_lens=[1024, 64, 64],
            ),
        )
        z.save_pretrained(root / "z-image")
    samples = root / "samples"
    samples.mkdir(exist_ok=True)
    Image.new("RGB", (64, 64), "#1166cc").save(samples / "blue.png")
    (samples / "blue.txt").write_text("blue square")
    with av.open(str(samples / "tiny.mp4"), "w") as container:
        stream = container.add_stream("mpeg4", rate=8)
        stream.codec_context.width = stream.codec_context.height = 64
        stream.codec_context.pix_fmt = "yuv420p"
        for i in range(5):
            frame = av.VideoFrame.from_image(Image.new("RGB", (64, 64), (i * 8, 30, 200)))
            for packet in stream.encode(frame):
                container.mux(packet)
        for packet in stream.encode():
            container.mux(packet)
    (samples / "tiny.txt").write_text("blue square")


if __name__ == "__main__":
    build(Path(sys.argv[1]).absolute())
