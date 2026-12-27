from pathlib import Path

import torch


def collator(c, processor):
    fields = {v: k for k, v in c.get("custom_format_mapping", {}).items() if isinstance(v, str)}

    def asset_path(value):
        # Only local datasets can reference sibling media by path. Hub rows
        # must carry the actual image or audio, not an arbitrary local path.
        roots = [
            Path(p).resolve().parent
            for key in ("local_datasets", "local_eval_datasets")
            for p in c.get(key, [])
        ]
        for root in roots:
            candidate = (root / value).resolve()
            if candidate.is_relative_to(root) and candidate.is_file():
                return candidate
        raise ValueError("图片或音频必须位于所选本机数据文件的目录内，或嵌入数据集")

    def field(row, role, *fallbacks):
        return next((row[k] for k in (fields.get(role, role), *fallbacks) if k in row), None)

    def vision(rows):
        from io import BytesIO

        from flow import VIDEO_EXTENSIONS
        from PIL import Image, ImageOps

        def picture(value):
            if isinstance(value, dict):
                value = value.get("bytes") or value.get("path")
            if isinstance(value, (str, bytes)):
                source = BytesIO(value) if isinstance(value, bytes) else asset_path(value)
                with Image.open(source) as opened:
                    image = ImageOps.exif_transpose(opened).convert("RGB")
            elif isinstance(value, Image.Image):
                image = ImageOps.exif_transpose(value).convert("RGB")
            else:
                raise ValueError("视觉训练样本缺少图像")
            if c.get("vision_image_size"):
                image.thumbnail([c["vision_image_size"]] * 2)
            return image

        def movie(value):
            import av
            import numpy as np

            file = asset_path(value)
            frames = []
            with file.open("rb") as raw, av.open(raw, format=VIDEO_EXTENSIONS[file.suffix.lower()]) as source:
                for frame in source.decode(video=0):
                    frames.append(np.asarray(picture(frame.to_image())))
                    if len(frames) == 8:
                        break
            if not frames:
                raise ValueError("视频中没有可读取的帧")
            return np.stack(frames)

        chats, prefixes, images, videos = [], [], [], []
        for row in rows:
            source = field(row, "image", "video")
            video = isinstance(source, str) and Path(source).suffix.lower() in VIDEO_EXTENSIONS
            if video:
                videos.append(movie(source))
            else:
                images.append(picture(source))
            prompt = field(row, "user", "question", "prompt", "instruction") or (
                "描述这段视频。" if video else "描述这张图像。"
            )
            answer = field(
                row,
                "assistant",
                fields.get("caption", "caption"),
                fields.get("text", "text"),
                "answer",
                "output",
            )
            if not isinstance(answer, str) or not answer.strip():
                raise ValueError("视觉训练样本需要回答或图片说明")
            messages = [
                {
                    "role": "user",
                    "content": [
                        {"type": "video" if video else "image"},
                        {"type": "text", "text": str(prompt)},
                    ],
                },
                {"role": "assistant", "content": [{"type": "text", "text": answer}]},
            ]
            chat = processor.apply_chat_template(messages, tokenize=False)
            chats.append(chat)
            if c.get("train_on_completions"):
                position = chat.rfind(answer.strip())
                if position < 1:
                    raise ValueError("当前模型模板无法区分回答，请检查视觉样本或关闭仅计算回答损失")
                prefixes.append(chat[:position])
        if images and videos:
            raise ValueError("图像和视频请分开训练")
        if videos and not getattr(processor, "video_processor", None):
            raise ValueError("当前视觉模型不支持视频输入")
        media = {"videos": videos} if videos else {"images": images}
        data = processor(text=chats, padding=True, return_tensors="pt", **media)
        labels = data.input_ids.clone()
        if labels.shape[1] > c.get("max_seq_length", 2048):
            raise ValueError("视觉样本超过最大序列长度，请减小素材尺寸或增加序列长度")
        labels[data.attention_mask == 0] = -100
        for key in ("image_token_id", "video_token_id"):
            if isinstance(getattr(processor, key, None), int):
                labels[labels == getattr(processor, key)] = -100
        if prefixes:
            # Compare the expanded visual tokens. Counting the textual image
            # placeholder alone would train on the prompt as well.
            hidden = processor(text=prefixes, padding=True, return_tensors="pt", **media)
            for i in range(len(rows)):
                real = data.attention_mask[i].bool().nonzero(as_tuple=True)[0]
                before = hidden.input_ids[i][hidden.attention_mask[i].bool()]
                width = min(len(real), len(before))
                mismatch = (data.input_ids[i, real[:width]] != before[:width]).nonzero()
                until = int(mismatch[0].item()) if len(mismatch) else width
                if until == 0 or until < width - 4:
                    raise ValueError("无法对齐视觉提示词和回答，请核对模型的聊天模板")
                labels[i, real[:until]] = -100
                if not torch.any(labels[i, 1:] != -100):
                    raise ValueError("视觉数据掩码后没有可训练的回答")
        data["labels"] = labels
        return data

    def audio(rows):
        import soundfile as sf

        clips, text = [], []
        rate = processor.feature_extractor.sampling_rate
        for row in rows:
            value = field(row, "audio")
            if isinstance(value, str):
                clip, sr = sf.read(asset_path(value))
                if clip.ndim > 1:
                    clip = clip.mean(axis=1)
            elif hasattr(value, "get_all_samples"):
                samples = value.get_all_samples()
                clip, sr = samples.data.mean(0).numpy(), samples.sample_rate
            else:
                clip, sr = value["array"], value["sampling_rate"]
            if rate != sr:
                from scipy.signal import resample_poly

                clip = resample_poly(clip, rate, sr)
            clips.append(clip)
            text.append(field(row, "text", "transcript"))
        data = processor.feature_extractor(clips, sampling_rate=rate, return_tensors="pt")
        labels = processor.tokenizer(text, padding=True, return_tensors="pt")
        data["labels"] = labels.input_ids.masked_fill(labels.attention_mask.ne(1), -100)
        return data

    def decision(rows):
        data = processor(
            [str(field(row, "text", "input", "prompt")) for row in rows],
            padding=True,
            truncation=True,
            max_length=c.get("max_seq_length", 2048),
            return_tensors="pt",
        )
        data["labels"] = torch.tensor([int(field(row, "label", "target")) for row in rows])
        return data

    return vision if c.get("is_dataset_image") else audio if c.get("is_dataset_audio") else decision
