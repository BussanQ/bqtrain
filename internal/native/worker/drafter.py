"""Train one speculative decoder against an already saved, frozen target."""

import itertools
import json
import math
from pathlib import Path

from samples import datasets_for, model_path, tokens


def target_model(c, backend):
    import torch
    import transformers as tf

    out = Path(c["output_dir"])
    adapter_file = out / "adapter_config.json"
    adapter = json.loads(adapter_file.read_text()) if adapter_file.is_file() else {}
    base = Path(adapter.get("base_model_name_or_path") or out)
    if not base.is_absolute():
        raise ValueError("草稿训练需要本机已缓存的基础模型")
    if "lora_parameters" in adapter:
        import mlx.core as mx
        from convert import mlx_export

        # The numerical bridge lives in the worker's disposable directory.
        base = Path.cwd() / "target"
        base.mkdir()
        mlx_export(out, base, adapter, "merged", False)
        mx.clear_cache()
        adapter = {}
    tok = tf.AutoTokenizer.from_pretrained(out, local_files_only=True, trust_remote_code=False)
    options = dict(trust_remote_code=False, use_safetensors=True, local_files_only=True)
    if backend == "cuda":
        options.update(device_map={"": 0}, dtype="auto")
        if c.get("load_in_4bit"):
            options["quantization_config"] = tf.BitsAndBytesConfig(load_in_4bit=True)
    else:
        options.update(dtype=torch.float32)
    model = tf.AutoModelForCausalLM.from_pretrained(base, **options)
    if adapter:
        from peft import PeftModel

        model = PeftModel.from_pretrained(model, str(out), is_trainable=False, local_files_only=True)
    model.eval()
    model.requires_grad_(False)
    return model, tok


def examples(c, model, tok, stop):
    import torch

    opts = c["drafter"]
    rows, _ = datasets_for(c)
    data = []
    for row in itertools.islice(rows, opts.get("max_examples", 2000)):
        if stop.exists():
            break
        ids, labs, _, _ = tokens(row, c, tok)
        if opts.get("data_source") == "regenerate" and len(ids) > 1:
            prompt = next((i for i, v in enumerate(labs) if v != -100), 0) or max(1, len(ids) // 2)
            src = torch.tensor([ids[:prompt]], device=model.device)
            with torch.no_grad():
                sequence = model.generate(
                    input_ids=src,
                    attention_mask=torch.ones_like(src),
                    do_sample=False,
                    max_new_tokens=min(128, c.get("max_seq_length", 2048) - prompt),
                    pad_token_id=tok.pad_token_id,
                )
            ids = sequence[0].tolist()
            labs = [-100] * prompt + ids[prompt:]
        if len(ids) > opts.get("draft_steps", 3) + 1 and any(x != -100 for x in labs[1:]):
            data.append({"input_ids": ids, "labels": labs})
    return data


def train(c, backend, emit):
    if backend == "cuda":
        import unsloth  # noqa: F401
    import torch
    import transformers as tf
    from unsloth_zoo import speculative as spec

    opts = c["drafter"]
    seed = c.get("random_seed", 3407)
    tf.set_seed(seed)
    target, tok = target_model(c, backend)
    parts = spec.resolve_text_parts(target)
    config = parts["config"]
    layers = int(config.num_hidden_layers)
    depth = opts.get("draft_steps", 3)
    strategy = opts.get("strategy", "auto")
    if strategy == "auto":
        strategy = "mtp" if spec.mtp_family_name(config) else "eagle3"
    stop = Path(c["output_dir"]) / ".stop"
    emit("draft", strategy=strategy, message="正在为草稿模型准备样本")
    data = examples(c, target, tok, stop)
    if stop.exists():
        return dict(stopped=True)
    if not data:
        raise ValueError("没有足够长的草稿模型训练样本")
    dest = Path(c["_draft_dir"])
    args = dict(
        output_dir=str(dest),
        use_cpu=backend != "cuda",
        per_device_train_batch_size=c.get("batch_size", 1),
        gradient_accumulation_steps=c.get("gradient_accumulation_steps", 1),
        seed=seed,
        logging_steps=1,
        num_train_epochs=opts.get("epochs", 1),
        learning_rate=float(opts.get("learning_rate") or 1e-4),
        optim="adamw_torch",
        report_to="none",
        disable_tqdm=True,
        save_strategy="no",
    )
    if strategy == "eagle3":
        ids = spec.build_eagle3_vocab_map([r["input_ids"] for r in data], int(config.vocab_size))
        aux = [1, layers // 2, layers - 1] if 4 <= layers < 8 else None
        draft = spec.build_eagle3_drafter(target, *ids, aux_layer_ids=aux)
        arguments = spec.Eagle3TrainingArguments(**args, eagle3_ttt_steps=depth)
        trainer = spec.UnslothEagle3Trainer
    elif strategy == "dspark":
        if config.model_type not in ("qwen3", "qwen3_moe"):
            raise ValueError("DSpark 需要 Qwen3 基座")
        ids = sorted(set([0, layers // 2, layers - 1]))
        mask = next((i for i in (tok.mask_token_id, tok.pad_token_id, tok.eos_token_id) if i is not None), 0)
        anchors = min(512, max(len(r["input_ids"]) for r in data))
        draft = spec.Qwen3DSparkDrafter.from_target(
            target,
            ids,
            mask,
            num_draft_layers=min(layers, 5),
            block_size=depth + 1,
            num_anchors=anchors,
            markov_rank=min(config.hidden_size, 256),
            dtype=torch.float32,
        )
        draft.freeze_shared()
        arguments = spec.DSparkTrainingArguments(**args, dspark_num_anchors=anchors)
        trainer = spec.UnslothDSparkTrainer
    else:
        if not spec.mtp_family_name(config):
            raise ValueError("基础模型架构不支持 MTP 草稿头")
        source = model_path(c)
        if not Path(source).is_absolute():
            from huggingface_hub import snapshot_download

            source = snapshot_download(source, local_files_only=True)
        state = None
        info = {"source": source, "num_layers": 1}
        if spec.find_mtp_tensor_names(source, config=config):
            state, info = spec.load_mtp_state_dict(source, config=config)
        draft = spec.build_mtp_head(target, state_dict=state, dtype=torch.float32, device=target.device)
        arguments = spec.MTPTrainingArguments(**args, mtp_num_steps=depth)
        trainer = spec.UnslothMTPTrainer

    class Events(tf.TrainerCallback):
        def on_step_end(self, args, state, control, **kwargs):
            if stop.exists():
                control.should_training_stop = True
            return control

        def on_log(self, args, state, control, logs=None, **kwargs):
            if "loss" in (logs or {}):
                value = float(logs["loss"])
                if not math.isfinite(value):
                    raise ValueError("草稿训练损失不是有限值")
                emit(
                    "draft",
                    strategy=strategy,
                    step=state.global_step,
                    total_steps=state.max_steps,
                    loss=value,
                    message="正在训练草稿模型",
                )

    runner = trainer(
        model=draft,
        target_model=target,
        args=arguments,
        train_dataset=data,
        processing_class=tok,
        callbacks=[Events()],
    )
    runner.train()
    if strategy == "eagle3":
        spec.save_eagle3_drafter(str(dest), draft, c["output_dir"], depth)
    elif strategy == "dspark":
        draft.save_pretrained(str(dest))
    else:
        spec.save_mtp_head(str(dest), draft.state_dict(), info)
    return dict(strategy=strategy, stopped=stop.exists(), samples=len(data))
