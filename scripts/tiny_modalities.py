"""Small randomly initialized model and dataset fixtures, for offline module checks."""

import json
import sys
import wave
from pathlib import Path

import torch
import transformers as tf
from PIL import Image

sys.path.insert(0, str(Path(__file__).parent))
from tiny_model import make


def create(root):
    source = root / "tiny-base"
    make(source)
    tokenizer = tf.AutoTokenizer.from_pretrained(source)
    config = tf.LlamaConfig.from_pretrained(source)
    torch.manual_seed(3407)

    def dataset(name, rows):
        folder = root / name
        folder.mkdir(exist_ok=True)
        (folder / "train.jsonl").write_text("".join(json.dumps(row) + "\n" for row in rows))
        return folder

    path = dataset(
        "decision", [{"text": text, "label": i % 2} for i, text in enumerate(["blue", "red", "sky", "sun"])]
    )
    tf.LlamaForSequenceClassification(config).save_pretrained(path)
    tokenizer.save_pretrained(path)

    path = dataset(
        "embedding",
        [
            {"anchor": color, "positive": item}
            for color, item in [("blue", "sky"), ("red", "rose"), ("yellow", "sun"), ("green", "grass")]
        ],
    )
    tf.LlamaModel(config).save_pretrained(path)
    tokenizer.save_pretrained(path)

    (root / "audio").mkdir(exist_ok=True)
    audio = root / "audio" / "fixture.wav"
    with wave.open(str(audio), "wb") as f:
        f.setparams((1, 2, 16000, 16000, "NONE", "not compressed"))
        f.writeframes(b"\0\0" * 16000)
    path = dataset("audio", [{"audio": str(audio), "text": "test"}] * 2)
    vocab = json.loads((source / "tokenizer.json").read_text())["model"]["vocab"]
    for word in ("<|endoftext|>", "<|startoftranscript|>", "<|notimestamps|>"):
        vocab[word] = len(vocab)
    audio_tok = tf.WhisperTokenizer(vocab=vocab, merges=[], pad_token="<|endoftext|>")
    features = tf.WhisperFeatureExtractor(feature_size=20, chunk_length=1)
    whisper = tf.WhisperConfig(
        vocab_size=len(audio_tok),
        num_mel_bins=20,
        d_model=32,
        encoder_layers=1,
        encoder_attention_heads=2,
        encoder_ffn_dim=64,
        decoder_layers=1,
        decoder_attention_heads=2,
        decoder_ffn_dim=64,
        max_source_positions=50,
        max_target_positions=64,
        suppress_tokens=[],
        begin_suppress_tokens=[],
        pad_token_id=audio_tok.pad_token_id,
        bos_token_id=audio_tok.bos_token_id,
        eos_token_id=audio_tok.eos_token_id,
        decoder_start_token_id=vocab["<|startoftranscript|>"],
    )
    tf.WhisperForConditionalGeneration(whisper).save_pretrained(path)
    tf.WhisperProcessor(feature_extractor=features, tokenizer=audio_tok).save_pretrained(path)

    (root / "vision").mkdir(exist_ok=True)
    picture = root / "vision" / "color.png"
    Image.new("RGB", (32, 32), "#1177cc").save(picture)
    path = dataset("vision", [{"image": str(picture), "question": "Color?", "answer": "blue"}] * 2)
    tokenizer.add_tokens(["<image>"], special_tokens=True)
    config.vocab_size = len(tokenizer)
    clip = tf.CLIPVisionConfig(
        hidden_size=32,
        intermediate_size=64,
        num_hidden_layers=2,
        num_attention_heads=2,
        image_size=32,
        patch_size=8,
    )
    llava = tf.LlavaConfig(
        text_config=config,
        vision_config=clip,
        image_token_index=tokenizer.convert_tokens_to_ids("<image>"),
        image_seq_length=16,
    )
    tf.LlavaForConditionalGeneration(llava).save_pretrained(path)
    image = tf.CLIPImageProcessor(size={"shortest_edge": 32}, crop_size={"height": 32, "width": 32})
    template = """{% for m in messages %}{{ m['role'] + ': ' }}{% for part in m['content'] %}{{ '<image>' if part['type']=='image' else part['text'] }}{% endfor %}{{ eos_token }}{% endfor %}"""
    tf.LlavaProcessor(
        image_processor=image,
        tokenizer=tokenizer,
        patch_size=8,
        vision_feature_select_strategy="default",
        num_additional_image_tokens=1,
        chat_template=template,
    ).save_pretrained(path)

    # Tiny video-capable decoder. All frames, vocabulary and parameters are local.
    import av

    path = dataset("video", [{"video": "sample.mp4", "question": "What color?", "answer": "blue"}] * 2)
    with av.open(str(path / "sample.mp4"), "w") as container:
        stream = container.add_stream("mpeg4", rate=8)
        stream.codec_context.width = stream.codec_context.height = 32
        stream.codec_context.pix_fmt = "yuv420p"
        for i in range(8):
            frame = av.VideoFrame.from_image(Image.new("RGB", (32, 32), (i * 7, 50, 220)))
            for packet in stream.encode(frame):
                container.mux(packet)
        for packet in stream.encode():
            container.mux(packet)
    tokens = ["<|image_pad|>", "<|video_pad|>", "<|vision_start|>", "<|vision_end|>"]
    tokenizer.add_tokens(tokens, special_tokens=True)
    image_id, video_id, start_id, end_id = tokenizer.convert_tokens_to_ids(tokens)
    config = tf.Qwen2VLConfig(
        text_config=dict(
            vocab_size=len(tokenizer),
            hidden_size=32,
            intermediate_size=64,
            num_attention_heads=4,
            num_key_value_heads=2,
            num_hidden_layers=1,
            max_position_embeddings=512,
            pad_token_id=3,
            eos_token_id=2,
            bos_token_id=1,
            rope_parameters={"rope_type": "default", "rope_theta": 10000.0, "mrope_section": [1, 1, 2]},
        ),
        vision_config=dict(
            depth=1,
            embed_dim=32,
            hidden_size=32,
            num_heads=4,
            patch_size=8,
            temporal_patch_size=2,
            spatial_merge_size=2,
        ),
        image_token_id=image_id,
        video_token_id=video_id,
        vision_start_token_id=start_id,
        vision_end_token_id=end_id,
    )
    tf.Qwen2VLForConditionalGeneration(config).save_pretrained(path)
    components = dict(min_pixels=1024, max_pixels=1024, patch_size=8, temporal_patch_size=2, merge_size=2)
    template = template.replace("<image>", "<|vision_start|><|video_pad|><|vision_end|>").replace(
        "=='image'", "=='video'"
    )
    tf.Qwen2VLProcessor(
        tokenizer=tokenizer,
        image_processor=tf.Qwen2VLImageProcessor(**components),
        video_processor=tf.Qwen2VLVideoProcessor(**components),
        chat_template=template,
    ).save_pretrained(path)


def verify_exports(root, exports, modes):
    from peft import PeftModel

    for mode in modes:
        adapter, merged = exports / f"export-{mode}", exports / f"merged-{mode}"
        loader = {
            "decision": tf.AutoModelForSequenceClassification,
            "embedding": tf.AutoModel,
            "audio": tf.AutoModelForSpeechSeq2Seq,
            "vision": tf.AutoModelForImageTextToText,
            "video": tf.AutoModelForImageTextToText,
        }[mode]
        base = loader.from_pretrained(root / mode, dtype="auto", local_files_only=True)
        reference = PeftModel.from_pretrained(base, str(adapter), local_files_only=True).merge_and_unload()
        actual = loader.from_pretrained(merged, dtype="auto", local_files_only=True)
        assert type(reference) is type(actual), mode
        expected = reference.half().state_dict()
        weights = actual.state_dict()
        assert weights.keys() == expected.keys(), mode
        for name, value in weights.items():
            torch.testing.assert_close(value, expected[name], rtol=0, atol=0, msg=f"{mode}: {name}")
        if mode == "embedding":
            from sentence_transformers import SentenceTransformer

            for folder in (adapter, merged):
                assert (folder / "1_Pooling" / "config.json").is_file()
                encoder = SentenceTransformer(str(folder), device="cpu", local_files_only=True)
                assert encoder.encode(["blue"]).shape == (1, 64)
        elif mode in ("vision", "video", "audio"):
            original = tf.AutoProcessor.from_pretrained(root / mode)
            for folder in (adapter, merged):
                assert type(tf.AutoProcessor.from_pretrained(folder)) is type(original)


if __name__ == "__main__":
    root = Path(sys.argv[1]).absolute()
    if len(sys.argv) > 2:
        verify_exports(root, Path(sys.argv[2]), sys.argv[3:])
    else:
        create(root)
