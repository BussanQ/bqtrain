"""Local textual inversion and weighted CLIP windows for SD and SDXL."""

import torch


def load_vectors(pipe, c):
    from safetensors.torch import load_file

    for item in c.get("embeddings", []):
        weights = load_file(item["id"], device="cpu")
        for key, tokenizer, encoder in encoders(pipe, c):
            tensor = weights.get(key)
            if tensor is None and len(weights) == 1 and c["model_family"] == "sd15":
                tensor = next(iter(weights.values()))
            if (
                tensor is None
                or tensor.shape[-1] != encoder.config.hidden_size
                or not torch.isfinite(tensor).all()
            ):
                raise ValueError("文本嵌入与当前编码器不匹配：" + key)
            if tensor.ndim == 1:
                tensor = tensor.unsqueeze(0)
            pipe.load_textual_inversion(tensor, token=item["token"], tokenizer=tokenizer, text_encoder=encoder)


def encoders(pipe, c):
    items = [("clip_l", pipe.tokenizer, pipe.text_encoder)]
    if c["model_family"] == "sdxl":
        items.append(("clip_g", pipe.tokenizer_2, pipe.text_encoder_2))
    return items


def split_windows(pipe, pieces, tokenizer, ctx):
    capacity = ctx - 2
    if not 1 <= capacity <= 2046:
        raise ValueError("无法识别 CLIP 的输入窗口")
    rows = [[]]
    for item in pieces:
        if item.get("break"):
            rows.append([])
            continue
        text = pipe.maybe_convert_prompt(item.get("text", ""), tokenizer)
        ids = tokenizer(text, add_special_tokens=False, truncation=False).input_ids
        for token in ids:
            if len(rows[-1]) >= capacity:
                rows.append([])
            rows[-1].append((token, float(item["weight"])))
            if len(rows) > 32:
                raise ValueError("提示词超过 32 个编码窗口，请缩短")
    if len(rows) > 32:
        raise ValueError("分段过多，请减少 BREAK")
    return rows


def encode_windows(rows, count, tokenizer, encoder, ctx, device, xl, skip):
    ids = []
    weights = []
    masks = []
    for chunk in rows + [[] for _ in range(count - len(rows))]:
        n = len(chunk) + 2
        ids.append(
            [tokenizer.bos_token_id]
            + [t for t, _ in chunk]
            + [tokenizer.eos_token_id]
            + [tokenizer.pad_token_id] * (ctx - n)
        )
        weights.append([1.0] + [w for _, w in chunk] + [1.0] * (ctx - n + 1))
        masks.append([1] * n + [0] * (ctx - n))
    tokens = torch.tensor(ids, device=device)
    mask = torch.tensor(masks, device=device) if getattr(encoder.config, "use_attention_mask", False) else None
    output = encoder(tokens, attention_mask=mask, output_hidden_states=True)
    if xl or skip:
        depth = (2 if xl else 1) + skip
        if depth > len(output.hidden_states):
            raise ValueError("跳过层数超出此文本编码器的深度")
        state = output.hidden_states[-depth]
        if not xl:
            state = encoder.text_model.final_layer_norm(state)
    else:
        state = output.last_hidden_state
    factors = torch.tensor(weights, device=state.device, dtype=torch.float32).unsqueeze(-1)
    original = state.float()
    weighted = original * factors
    # Keep each window's RMS stable even for negative text weights.
    ratio = (
        original.square().mean(dim=(1, 2), keepdim=True).sqrt()
        / weighted.square().mean(dim=(1, 2), keepdim=True).clamp_min(1e-10).sqrt()
    )
    embedded = (weighted * ratio).to(state.dtype).reshape(1, -1, state.shape[-1])
    pooled = getattr(output, "text_embeds", None)
    return embedded, None if pooled is None else pooled[: len(rows)].mean(dim=0, keepdim=True)


@torch.no_grad()
def apply_weights(pipe, c, args):
    if not c.get("prompt_parts") or c["model_family"] not in {"sd15", "sdxl"}:
        return
    xl = c["model_family"] == "sdxl"
    positive = c["prompt_parts"]
    negative = c.get("negative_prompt_parts", [])
    parsed = []
    length = 1
    for _, tokenizer, encoder in encoders(pipe, c):
        size = min(encoder.config.max_position_embeddings, tokenizer.model_max_length)
        pos = split_windows(pipe, positive, tokenizer, size)
        neg = split_windows(pipe, negative, tokenizer, size)
        length = max(length, len(pos), len(neg))
        parsed.append((pos, neg, tokenizer, encoder, size))
    if length == 1 and all(
        len(items) == 1 and items[0].get("text") == c.get(key) and items[0]["weight"] == 1
        for key, items in [("prompt", positive), ("negative_prompt", negative)]
        if items
    ):
        return
    if c.get("batch"):
        raise ValueError("加权或长提示词请使用逐张生成")
    device = pipe._execution_device
    skip = int(c.get("clip_skip", 0))
    pos_embeds, neg_embeds = [], []
    pos_pool = neg_pool = None
    for pos, neg, tokenizer, encoder, size in parsed:
        p, pos_pool = encode_windows(pos, length, tokenizer, encoder, size, device, xl, skip)
        if xl and not negative and getattr(pipe.config, "force_zeros_for_empty_prompt", False):
            n = torch.zeros_like(p)
            neg_pool = torch.zeros_like(pos_pool) if pos_pool is not None else None
        else:
            n, neg_pool = encode_windows(neg, length, tokenizer, encoder, size, device, xl, 0)
        pos_embeds.append(p)
        neg_embeds.append(n)
    args.pop("prompt", None)
    args.pop("negative_prompt", None)
    args["prompt_embeds"] = torch.cat(pos_embeds, -1)
    args["negative_prompt_embeds"] = torch.cat(neg_embeds, -1)
    if xl:
        args["pooled_prompt_embeds"] = pos_pool
        args["negative_pooled_prompt_embeds"] = neg_pool
