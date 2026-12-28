"""Apple Silicon causal LM training using MLX primitives and mlx-lm adapters."""

import json
import math
import random
import shutil
from pathlib import Path

import mlx.core as mx
import mlx.nn as nn
import mlx.optimizers as optim
from mlx.utils import tree_flatten, tree_map, tree_unflatten
from mlx_lm import load
from mlx_lm.tuner.trainer import grad_checkpoint
from mlx_lm.tuner.utils import linear_to_lora_layers
from mlx_lm.utils import quantize_model, save_config, save_model
from samples import datasets_for, model_path, tokens


def save_weights(dest, source, model, tokenizer, config):
    # mlx-lm's high-level save also copies Python modules from the input
    # repository. These runs only use built-in architectures and data files.
    save_model(dest, model, donate_model=False)
    save_config(
        config,
        config_path=dest / "config.json",
        keep_vision_config="vision_tower" in getattr(model, "model", {}),
    )
    tokenizer.save_pretrained(dest)
    generation = Path(source) / "generation_config.json"
    if generation.is_file():
        shutil.copyfile(generation, dest / generation.name)


def examples(dataset, tokenizer, c):
    buf, targets = [], []
    limit = c.get("max_seq_length", 2048)
    for row in dataset:
        ids, labels, _, _ = tokens(row, c, tokenizer)
        if not any(v != -100 for v in labels[1:]):
            continue
        if buf and (not c.get("packing") or len(buf) + len(ids) > limit):
            yield buf, targets
            buf, targets = [], []
        buf.extend(ids)
        targets.extend(labels)
    if buf:
        yield buf, targets


def train(c, backend, emit):
    seed = c.get("random_seed", 3407)
    mx.random.seed(seed)
    emit("phase", phase="loading_model", message="正在加载 MLX 模型")
    source = model_path(c)
    model, tokenizer, config = load(source, return_config=True, trust_remote_code=bool(c.get("_reviewed")))
    source = c.get("_original_model", source)
    if not Path(source).is_absolute():
        from huggingface_hub import snapshot_download

        source = snapshot_download(source, local_files_only=True)
    path = Path(c["output_dir"])
    resume = c.get("resume_from_checkpoint")
    full = not c.get("use_lora", c.get("training_type") != "Full Finetuning")
    if full and (config.get("quantization") or config.get("quantization_config")):
        raise ValueError("全量微调需要未量化模型")
    if full:
        # MLX initializes Adam moments in the parameter dtype. With FP16
        # the default epsilon and small second moments can both round to
        # zero, producing NaNs in the very first update.
        model.set_dtype(mx.float32)
        config["dtype"] = "float32"
        if "torch_dtype" in config:
            config["torch_dtype"] = "float32"
    if not full:
        if c.get("load_in_4bit") and not config.get("quantization"):
            model, config = quantize_model(model, config, 64, 4)
        model.freeze()
        targets = c.get("target_modules") or ["q_proj", "v_proj"]
        keys = sorted(
            {
                key
                for layer in model.layers
                for key, _ in layer.named_modules()
                if any(key == name or key.endswith("." + name) for name in targets)
            }
        )
        keys.extend(
            key
            for key, _ in model.named_modules()
            if key not in keys
            and any(
                key == name or key.endswith("." + name)
                for name in targets
                if name in ("embed_tokens", "lm_head")
            )
        )
        if not keys:
            raise ValueError("未匹配到指定的 LoRA 层，请检查目标模块")
        rank = c.get("lora_r", 16)
        params = dict(
            keys=keys,
            rank=rank,
            dropout=c.get("lora_dropout", 0),
            scale=c.get("lora_alpha", 16) / (math.sqrt(rank) if c.get("use_rslora") else rank),
        )
        adapter = dict(
            model=source,
            base_model_name_or_path=source,
            num_layers=len(model.layers),
            fine_tune_type="dora" if c.get("use_dora") else "lora",
            lora_parameters=params,
            load_in_4bit=bool(c.get("load_in_4bit")),
        )
        linear_to_lora_layers(model, len(model.layers), params, use_dora=c.get("use_dora", False))
    if c.get("gradient_checkpointing") not in (None, False, "false", "off", "none"):
        grad_checkpoint(model.layers[0])
    model.train()
    emit("phase", phase="loading_dataset", message="正在分词并准备样本")
    raw, valid = datasets_for(c)
    streamed = c.get("dataset_streaming", False)
    data = None if streamed else list(examples(raw, tokenizer, c))
    if data == []:
        raise ValueError("没有可训练的词元，请检查格式、序列长度与回复掩码")
    batch = c.get("batch_size", 1)
    accum = c.get("gradient_accumulation_steps", 1)
    per_epoch = math.ceil(len(data) / (batch * accum)) if data else 0
    total = c.get("max_steps") or per_epoch * c.get("num_epochs", 1)
    warmup = min(total, c.get("warmup_steps", int(total * c.get("warmup_ratio", 0))))
    lr = float(c["learning_rate"])
    name = c.get("optim", "adamw")
    choices = {
        "adamw": optim.AdamW,
        "adam": optim.Adam,
        "sgd": optim.SGD,
        "adafactor": optim.Adafactor,
        "lion": optim.Lion,
        "muon": optim.Muon,
    }
    if name in ("adamw_torch", "adamw_8bit"):
        name = "adamw"
    if name not in choices:
        raise ValueError("不支持此 MLX 优化器")
    import inspect

    options = {
        "weight_decay": c.get("weight_decay", 0),
        "betas": [c.get("adam_beta1", 0.9), c.get("adam_beta2", 0.999)],
    }
    fields = inspect.signature(choices[name]).parameters
    opt = choices[name](learning_rate=lr, **{k: v for k, v in options.items() if k in fields})
    start = count = 0
    if resume:
        folder = Path(resume)
        state = json.loads((folder / "bq_state.json").read_text())
        start, count = state["step"], state["num_tokens"]
        if total <= start:
            raise ValueError("总步数必须大于检查点步数")
        if full:
            updated, _ = load(str(folder), trust_remote_code=False)
            model.update(updated.parameters())
        else:
            if json.loads((folder / "adapter_config.json").read_text()) != adapter:
                raise ValueError("恢复的 LoRA 参数与检查点不匹配")
            model.load_weights(str(folder / "adapters.safetensors"), strict=False)
        opt.state = tree_unflatten(list(mx.load(str(folder / "optimizer.safetensors")).items()))
    if streamed:
        iterator = iter(examples(raw, tokenizer, c))
        for _ in range(start * batch * accum):
            next(iterator)
    else:
        order = list(range(len(data)))

    def pack(items):
        width = max(len(x[0]) for x in items)
        x = mx.array([ids + [0] * (width - len(ids)) for ids, _ in items])
        y = mx.array([labs + [-100] * (width - len(labs)) for _, labs in items])
        return x[:, :-1], y[:, 1:]

    def loss(module, inputs, labels):
        logits = module(inputs)
        mask = labels != -100
        ce = nn.losses.cross_entropy(logits, mx.where(mask, labels, 0))
        return (ce.astype(mx.float32) * mask).sum() / mask.sum()

    grad = nn.value_and_grad(model, loss)
    val_interval = max(1, math.ceil(total * c.get("eval_steps", 0)))
    best, stale = float("inf"), 0
    saved = []

    def write_model(dest):
        finite = [
            mx.all(mx.isfinite(p))
            for _, p in tree_flatten(model.trainable_parameters())
            if mx.issubdtype(p.dtype, mx.floating)
        ]
        if not finite or not mx.all(mx.stack(finite)).item():
            raise ValueError("训练参数含非有限值，未保存权重。请降低学习率并检查训练数据")
        if full:
            save_weights(dest, source, model, tokenizer, config)
        else:
            mx.save_safetensors(
                str(dest / "adapters.safetensors"), dict(tree_flatten(model.trainable_parameters()))
            )
            (dest / "adapter_config.json").write_text(json.dumps(adapter, indent=2))
            tokenizer.save_pretrained(dest)

    def checkpoint(step):
        target = path / f"checkpoint-{step}"
        temp = path / f".saving-{step}"
        temp.mkdir()
        write_model(temp)
        mx.save_safetensors(str(temp / "optimizer.safetensors"), dict(tree_flatten(opt.state)))
        (temp / "bq_state.json").write_text(
            json.dumps(dict(step=step, model=c["model_name"], num_tokens=count))
        )
        temp.rename(target)
        saved.append(target)
        emit("checkpoint", step=step)
        if c.get("save_total_limit") and len(saved) > c["save_total_limit"]:
            shutil.rmtree(saved.pop(0))

    writer = None
    if c.get("enable_tensorboard"):
        from tensorboardX import SummaryWriter

        writer = SummaryWriter(c.get("tensorboard_dir") or str(path / "logs"))
    if c.get("enable_wandb"):
        import wandb

        wandb.init(project=c.get("wandb_project") or "BQTrain", dir=str(path))
    stopped = False
    emit("phase", phase="training", message="正在训练 MLX 模型")
    for step in range(start + 1, total + 1):
        mx.random.seed((seed + step) % (2**32))
        if data and (step == start + 1 or (step - 1) % per_epoch == 0):
            order = list(range(len(data)))
            random.Random(seed + (step - 1) // per_epoch).shuffle(order)
        scale = 1.0
        sched = c.get("lr_scheduler_type", "linear")
        if step <= warmup and sched != "constant":
            scale = step / warmup
        elif sched in ("linear", "cosine"):
            ratio = max(0, step - 1 - warmup) / max(1, total - warmup)
            scale = 1 - ratio if sched == "linear" else 0.5 * (1 + math.cos(math.pi * ratio))
        opt.learning_rate = lr * scale
        grads = None
        losses = []
        for i in range(accum):
            if data:
                offset = ((step - 1) % per_epoch * accum + i) * batch
                items = [data[j] for j in order[offset : offset + batch]]
                if not items:
                    break
            else:
                import itertools

                items = list(itertools.islice(iterator, batch))
                if not items:
                    raise ValueError("流式数据已读完，请减小训练步数")
            x, y = pack(items)
            value, delta = grad(model, x, y)
            grads = delta if grads is None else tree_map(lambda a, b: a + b, grads, delta)
            mx.eval(value, grads)
            losses.append(value.item())
            count += int((y != -100).sum().item())
        if not all(math.isfinite(x) for x in losses):
            raise ValueError("损失非有限值，请调低学习率")
        grads = tree_map(lambda a: a / len(losses), grads)
        if c.get("max_grad_value"):
            bound = c["max_grad_value"]
            grads = tree_map(lambda g: mx.clip(g, -bound, bound), grads)
        if c.get("max_grad_leaf_norm"):
            bound = c["max_grad_leaf_norm"]
            grads = tree_map(lambda g: g * mx.minimum(1.0, bound / (mx.linalg.norm(g) + 1e-8)), grads)
        grads, norm = optim.clip_grad_norm(grads, c.get("max_grad_norm") or 1e12)
        if not math.isfinite(norm.item()):
            raise ValueError("梯度含非有限值，请检查训练数据和学习率")
        opt.update(model, grads)
        mx.eval(model.parameters(), opt.state)
        point = dict(
            step=step,
            total_steps=total,
            epoch=step / per_epoch if per_epoch else 0,
            loss=sum(losses) / len(losses),
            learning_rate=lr * scale,
            grad_norm=norm.item(),
            num_tokens=count,
        )
        if valid is not None and (step % val_interval == 0 or step == total):
            model.eval()
            vals = [loss(model, *pack([item])).item() for item in examples(valid, tokenizer, c)]
            model.train()
            if not vals:
                raise ValueError("验证集没有有效样本")
            if not all(math.isfinite(v) for v in vals):
                raise ValueError("验证损失含非有限值，请降低学习率并检查训练样本")
            point["eval_loss"] = sum(vals) / len(vals)
            stale = 0 if point["eval_loss"] < best else stale + 1
            best = min(best, point["eval_loss"])
        emit("progress", **point)
        if writer:
            for k, v in point.items():
                writer.add_scalar(k, v, step)
        if c.get("enable_wandb"):
            wandb.log(point, step=step)
        stopped = (path / ".stop").exists()
        end = (
            step == total
            or stopped
            or (c.get("early_stopping_patience") and stale >= c["early_stopping_patience"])
        )
        if end or (c.get("save_steps") and step % c["save_steps"] == 0):
            checkpoint(step)
        if end:
            break
    emit("phase", phase="finalizing", message="正在保存权重与分词器")
    write_model(path)
    if writer:
        writer.close()
    return dict(stopped=stopped)
