"""PyTorch, Unsloth and TRL computation. The desktop owns all job transitions."""

import inspect
import json
import math
import os
import re
from pathlib import Path

from samples import datasets_for, gguf_location, tokens


def supported(factory, values):
    fields = inspect.signature(factory).parameters
    return {k: v for k, v in values.items() if v is not None and k in fields}


NUMBER = re.compile(r"[-+]?(?:[0-9]*\.)?[0-9]+(?:[eE][-+]?[0-9]+)?")


def extract_answer(text, rule):
    mode = rule.get("extract", "auto")
    if mode in ("none", "full"):
        return text
    tag = re.escape(rule.get("answer_tag") or "answer")
    if mode in ("auto", "xml_answer"):
        choices = re.findall(rf"<{tag}>(.*?)</{tag}>", text, re.S)
        if choices or mode == "xml_answer":
            return choices[-1].strip() if choices else ""
    if mode in ("auto", "boxed"):
        start = text.rfind(r"\boxed{")
        if start >= 0:
            start += len(r"\boxed{")
            depth = 1
            for i in range(start, len(text)):
                depth += (text[i] == "{") - (text[i] == "}")
                if depth == 0:
                    return text[start:i].strip()
        if mode == "boxed":
            return ""
    if mode == "hash" or mode == "auto" and "####" in text:
        return text.rpartition("####")[-1].strip() if "####" in text else ""
    if mode == "last_line":
        return text.splitlines()[-1].strip() if text else ""
    if mode == "last_number":
        numbers = NUMBER.findall(text)
        return numbers[-1] if numbers else ""
    return text


def reward_fn(rule):
    name = rule["type"]
    pattern = (
        re.compile(rule["pattern"], 0 if rule.get("case_sensitive") else re.I)
        if name == "regex_match"
        else None
    )

    def evaluate(completions, answer=None, **kwargs):
        scores = []
        for i, value in enumerate(completions):
            text = (value[-1]["content"] if isinstance(value, list) else value).strip()
            if name in ("exact_match", "numeric_match"):
                if not answer or answer[i] is None or not str(answer[i]).strip():
                    raise ValueError("匹配奖励需要填写非空的参考答案列")
                expected = str(answer[i]).strip()
                text = extract_answer(text, rule)
            if name == "exact_match":
                score = (
                    text == expected if rule.get("case_sensitive") else text.casefold() == expected.casefold()
                )
            elif name == "numeric_match":
                try:
                    numbers = NUMBER.findall(text)
                    score = abs(float(numbers[-1]) - float(expected)) <= rule.get("tolerance", 1e-6)
                except (IndexError, ValueError):
                    score = False
            elif name == "regex_match":
                score = (
                    pattern.fullmatch(text) if rule.get("full_match") else pattern.search(text)
                ) is not None
            elif name == "length_penalty":
                target = max(1, rule["target_chars"])
                score = -max(0, len(text) - target) / target
            elif name == "xml_format":
                think = re.escape(rule.get("think_tag") or "think")
                pattern_text = rf"<{think}>.*?</{think}>"
                if rule.get("answer_tag"):
                    tag = re.escape(rule["answer_tag"])
                    pattern_text += rf"\s*<{tag}>.*?</{tag}>"
                score = re.fullmatch(pattern_text, text, re.S) is not None
            else:
                raise ValueError("未知奖励规则")
            scores.append(float(score) * rule.get("weight", 1))
        return scores

    evaluate.__name__ = name
    return evaluate


def alignment(method, c, data):
    import trl

    name = method.upper()
    module = trl
    if not hasattr(module, name + "Trainer"):
        import importlib

        module = importlib.import_module("trl.experimental." + method)
    args, trainer = getattr(module, name + "Config"), getattr(module, name + "Trainer")
    spec = c.get("grpo" if method == "grpo" else "preference", {})
    if method == "kto" and (spec.get("label_column") or "label") not in data.column_names:
        from datasets import concatenate_datasets

        def labeled(column, label):
            return data.map(
                lambda row: {"completion": row[spec.get(column + "_column") or column], "label": label}
            )

        data = concatenate_datasets([labeled("chosen", True), labeled("rejected", False)]).shuffle(
            seed=c.get("random_seed", 3407)
        )
        spec = {**spec, "label_column": "label", "completion_column": "completion"}

    def format_row(row):
        def field(key):
            return row[spec.get(key + "_column") or key]

        prompt = field("prompt")
        if spec.get("system_prompt"):
            if isinstance(prompt, list):
                prompt = [{"role": "system", "content": spec["system_prompt"]}, *prompt]
            else:
                prompt = spec["system_prompt"] + "\n" + str(prompt)
        if method == "grpo":
            return {"prompt": prompt, "answer": row.get(spec.get("answer_column") or "answer", "")}
        if method == "kto":
            label = field("label")
            if str(label).lower() not in ("1", "0", "true", "false"):
                raise ValueError("KTO 标签需要布尔值或 0/1")
            return {
                "prompt": prompt,
                "completion": field("completion"),
                "label": str(label).lower() in ("true", "1"),
            }
        return {"prompt": prompt, "chosen": field("chosen"), "rejected": field("rejected")}

    train = data.map(format_row, remove_columns=data.column_names)
    extras = {}
    if method == "grpo":
        extras["reward_funcs"] = [reward_fn(rule) for rule in spec["rewards"]]
    keys = {
        "beta",
        "loss_type",
        "max_prompt_length",
        "max_completion_length",
        "num_generations",
        "temperature",
        "use_vllm",
        "vllm_gpu_memory_utilization",
        "desirable_weight",
        "undesirable_weight",
    }
    values = {key: spec[key] for key in keys if key in spec}
    if method == "grpo" and spec.get("use_vllm"):
        values["vllm_mode"] = "colocate"
        if spec.get("importance_sampling_correction") is not None:
            values["vllm_importance_sampling_correction"] = spec["importance_sampling_correction"]
    values["max_length"] = c.get("max_seq_length", 2048)
    return trainer, args, train, values, extras


def text_dataset(ds, tokenizer, c):
    def encode(batch):
        rows = zip(*batch.values())
        inputs, labs = [], []
        for values in rows:
            ids, labels, _, _ = tokens(dict(zip(batch.keys(), values)), c, tokenizer)
            if not any(x != -100 for x in labels[1:]):
                continue
            if c.get("packing") and inputs and len(inputs[-1]) + len(ids) <= c.get("max_seq_length", 2048):
                inputs[-1].extend(ids)
                labs[-1].extend(labels)
            else:
                inputs.append(ids)
                labs.append(labels)
        return {"input_ids": inputs, "labels": labs, "attention_mask": [[1] * len(ids) for ids in inputs]}

    return ds.map(encode, batched=True, remove_columns=ds.column_names)


def configure_rates(trainer, c):
    # Split the groups constructed by the chosen optimizer before the Trainer
    # creates its scheduler. Preserve weight decay and any optimizer-specific flags.
    ratio = c.get("loraplus_lr_ratio")
    embedding = c.get("embedding_learning_rate")
    if not ratio and not embedding:
        return
    optimizer = trainer.create_optimizer()
    names = {id(param): name for name, param in trainer.model.named_parameters()}
    groups = []
    for original in optimizer.param_groups:
        by_rate = {}
        for param in original["params"]:
            name = names.get(id(param), "")
            rate = original["lr"]
            if embedding and ("embed_tokens" in name or "lm_head" in name):
                rate = float(embedding)
            elif ratio and ("lora_B" in name or "lora_embedding_B" in name):
                rate *= float(ratio)
            by_rate.setdefault(rate, []).append(param)
        for rate, params in by_rate.items():
            groups.append({**original, "lr": rate, "params": params})
    optimizer.param_groups[:] = groups


def pin_adapter_base(folder, source, commit, subfolder=None):
    """Make the trained adapter usable offline without resolving a moving Hub ref."""
    config = folder / "adapter_config.json"
    if not config.is_file():
        return
    adapter = json.loads(config.read_text(encoding="utf-8"))
    repo = adapter.get("base_model_name_or_path") or source
    if Path(repo) == Path.cwd() / "reviewed_model":
        repo = source
    if Path(repo).is_absolute():
        base = Path(repo)
    else:
        from huggingface_hub import snapshot_download
        from huggingface_hub.errors import LocalEntryNotFoundError

        try:
            base = Path(
                snapshot_download(repo, revision=commit if repo == source else None, local_files_only=True)
            )
        except LocalEntryNotFoundError:
            # Some loaders transform or alias the original model ID. Never
            # substitute an unrelated model or fetch a second copy on save.
            return
    if subfolder and not (base / "config.json").exists():
        base = base / subfolder
    if (base / "config.json").is_file() and any(base.glob("model*.safetensors")):
        adapter["base_model_name_or_path"] = str(base)
        config.write_text(json.dumps(adapter, indent=2), encoding="utf-8")


def train(c, backend, emit):
    return run_ranks(c, backend, emit, fit)


def run_ranks(c, backend, emit, fit):
    if int(c.get("world_size", 1)) <= 1:
        return fit(c, backend, emit)
    import datetime

    import torch
    import torch.distributed as dist

    rank = int(os.environ["RANK"])
    size = int(os.environ["WORLD_SIZE"])
    if backend == "xpu":
        torch.xpu.set_device(rank)
    elif backend in ("cuda", "rocm"):
        torch.cuda.set_device(rank)
    else:
        os.environ["ACCELERATE_USE_CPU"] = "true"
    store = dist.FileStore(os.environ["BQTRAIN_DDP_STORE"], size)
    dist.init_process_group(
        backend="xccl" if backend == "xpu" else "nccl" if backend in ("cuda", "rocm") else "gloo",
        rank=rank,
        world_size=size,
        store=store,
        timeout=datetime.timedelta(minutes=5),
    )
    try:
        if c.get("parallel_mode") != "ddp":
            from unsloth.parallel_env import parse_parallel_spec, translate

            spec = parse_parallel_spec(os.environ["UNSLOTH_PARALLEL"])
            translate(spec, os.environ)

        def publish(event, **values):
            if not rank or event == "offload":
                emit(event, **values)

        result = fit(c, backend, publish)
        dist.barrier()
        return result
    finally:
        dist.destroy_process_group()


def fit(c, backend, emit):
    # Import first so Unsloth can patch Transformers and TRL before use.
    cuda = backend in ("cuda", "rocm", "xpu")
    distributed = int(c.get("world_size", 1)) > 1
    local_rank = int(os.environ["LOCAL_RANK"]) if distributed else 0
    structured = bool(c.get("is_decision") and c.get("decision_head"))
    if structured:
        try:
            from unsloth import DecisionTrainer, FastDecisionModel
        except ImportError as e:
            raise ImportError("结构化决策训练需要支持 FastDecisionModel 的 unsloth 和 unsloth_zoo") from e
        from decision import decision_dataset, load_decision, save_decision
    elif cuda:
        from unsloth import FastLanguageModel, FastVisionModel
    import torch
    import transformers as tf
    from peft import LoraConfig, get_peft_model

    path = Path(c["output_dir"])
    source, gguf = gguf_location(c)
    seed = c.get("random_seed", 3407)
    tf.set_seed(seed)
    full = not c.get("use_lora", c.get("training_type") != "Full Finetuning")
    checkpointing = c.get("gradient_checkpointing", False)
    if checkpointing in ("false", "none", "off", "0"):
        checkpointing = False
    elif checkpointing != "unsloth":
        checkpointing = bool(checkpointing)
    bf16 = torch.xpu.is_bf16_supported() if backend == "xpu" else cuda and torch.cuda.is_bf16_supported()
    method = c.get("rl_method")
    report = []
    if c.get("enable_wandb"):
        os.environ["WANDB_PROJECT"] = c.get("wandb_project") or "BQTrain"
        report.append("wandb")
    if c.get("enable_tensorboard"):
        report.append("tensorboard")
        os.environ["TENSORBOARD_LOGGING_DIR"] = c.get("tensorboard_dir") or str(path / "logs")
    emit("phase", phase="loading_model", message="正在加载训练模型")
    vision = bool(c.get("is_dataset_image"))
    audio = bool(c.get("is_dataset_audio"))
    decision = bool(c.get("is_decision"))
    embedding = bool(c.get("is_embedding"))
    adapter = dict(
        r=c.get("lora_r", 16),
        lora_alpha=c.get("lora_alpha", 16),
        lora_dropout=c.get("lora_dropout", 0),
        bias="none",
        use_rslora=c.get("use_rslora", False),
        use_dora=c.get("use_dora", False),
        target_modules=c.get("target_modules") or ["q_proj", "v_proj"],
    )
    if c.get("use_pissa"):
        adapter["init_lora_weights"] = "pissa"
    if c.get("use_loftq"):
        adapter["init_lora_weights"] = "loftq"
        if not cuda:
            from peft import LoftQConfig

            adapter["loftq_config"] = LoftQConfig(loftq_bits=4, loftq_iter=1)
    if structured:
        model, tok = load_decision(FastDecisionModel, c, source, checkpointing, full)
    elif cuda and not (audio or decision or embedding):
        loader = FastVisionModel if vision else FastLanguageModel
        from accelerator import loader_options

        options, peft_options = loader_options(c, source, gguf, full, checkpointing, local_rank)
        adapter.update(peft_options)
        model, tok = loader.from_pretrained(**options)
        if not full:
            if vision:
                adapter.pop("target_modules")
                for key in (
                    "finetune_vision_layers",
                    "finetune_language_layers",
                    "finetune_attention_modules",
                    "finetune_mlp_modules",
                ):
                    adapter[key] = c.get(key, True)
            model = loader.get_peft_model(
                model, **adapter, random_state=seed, use_gradient_checkpointing=checkpointing
            )
    elif embedding:
        from sentence_transformers import SentenceTransformer

        model = SentenceTransformer(
            source,
            device="xpu" if backend == "xpu" else "cuda" if cuda else "cpu",
            trust_remote_code=bool(c.get("_reviewed")),
            model_kwargs={"use_safetensors": True},
        )
        tok = model.tokenizer
        if not full:
            model.add_adapter(LoraConfig(task_type="FEATURE_EXTRACTION", **adapter))
    else:
        kwargs = dict(trust_remote_code=bool(c.get("_reviewed")), use_safetensors=True)
        if not cuda:
            # On CPU a checkpoint's FP16 dtype would also be used for Adam
            # moments. Near-zero gradients can then produce NaNs on step 1,
            # including a classification head saved alongside LoRA.
            kwargs["dtype"] = torch.float32
        if c.get("model_subfolder"):
            kwargs["subfolder"] = c["model_subfolder"]
        if cuda and c.get("load_in_4bit") and not full:
            kwargs["quantization_config"] = tf.BitsAndBytesConfig(load_in_4bit=True)
        loader = (
            tf.AutoModelForImageTextToText
            if vision
            else tf.AutoModelForSpeechSeq2Seq
            if audio
            else tf.AutoModelForSequenceClassification
            if decision
            else tf.AutoModelForCausalLM
        )
        model = loader.from_pretrained(source, **kwargs)
        tok = (tf.AutoProcessor if vision or audio else tf.AutoTokenizer).from_pretrained(
            source, trust_remote_code=bool(c.get("_reviewed"))
        )
        if not full:
            if audio:
                adapter["target_modules"] = ["q_proj", "v_proj"]
            model = get_peft_model(
                model,
                LoraConfig(
                    task_type=None if vision or audio else "SEQ_CLS" if decision else "CAUSAL_LM", **adapter
                ),
            )
    if not cuda and embedding:
        model.float()
    if not (vision or audio or structured) and tok.pad_token_id is None:
        tok.pad_token = tok.eos_token
        if not embedding:
            model.config.pad_token_id = tok.pad_token_id
    emit("phase", phase="loading_dataset", message="正在加载并整理样本")
    data, valid = datasets_for(c)
    trainer, arguments, additions, extra = tf.Trainer, tf.TrainingArguments, {}, {}
    if structured:
        trainer = DecisionTrainer
        data = decision_dataset(FastDecisionModel, data, tok, model)
        if valid is not None:
            valid = decision_dataset(FastDecisionModel, valid, tok, model)
    elif method:
        trainer, arguments, data, additions, extra = alignment(method, c, data)
        if valid is not None:
            valid = alignment(method, c, valid)[2]
    elif embedding:
        from sentence_transformers import (
            SentenceTransformerTrainer,
            SentenceTransformerTrainingArguments,
            losses,
        )

        trainer, arguments = SentenceTransformerTrainer, SentenceTransformerTrainingArguments
        extra["loss"] = losses.MultipleNegativesRankingLoss(model)
    elif vision or audio or decision:
        from modalities import collator

        extra["data_collator"] = collator(c, tok)
        additions["remove_unused_columns"] = False
    else:
        data = text_dataset(data, tok, c)
        if valid is not None:
            valid = text_dataset(valid, tok, c)
        extra["data_collator"] = tf.DataCollatorForSeq2Seq(tok, padding=True, label_pad_token_id=-100)
    values = dict(
        output_dir=str(path),
        num_train_epochs=c.get("num_epochs") or 1,
        max_steps=c.get("max_steps") or -1,
        learning_rate=float(c["learning_rate"]),
        per_device_train_batch_size=c.get("batch_size", 1),
        per_device_eval_batch_size=c.get("batch_size", 1),
        gradient_accumulation_steps=c.get("gradient_accumulation_steps", 1),
        weight_decay=c.get("weight_decay", 0.0),
        lr_scheduler_type=c.get("lr_scheduler_type", "linear"),
        warmup_steps=c.get("warmup_steps", c.get("warmup_ratio", 0.0)),
        optim=c.get("optim", "adamw_torch"),
        bf16=bf16,
        fp16=cuda and not bf16,
        use_cpu=backend == "cpu",
        ddp_find_unused_parameters=False if distributed and not vision else None,
        ddp_backend=("xccl" if backend == "xpu" else "nccl" if cuda else "gloo") if distributed else None,
        seed=seed,
        gradient_checkpointing=bool(checkpointing),
        log_level="error",
        logging_steps=1,
        logging_nan_inf_filter=False,
        logging_dir=c.get("tensorboard_dir"),
        report_to=report,
        disable_tqdm=True,
        save_strategy="steps" if c.get("save_steps") else "no",
        save_steps=c.get("save_steps") or 500,
        save_total_limit=c.get("save_total_limit") or None,
        eval_strategy="steps" if valid is not None else "no",
        eval_steps=c.get("eval_steps") or None,
        include_num_input_tokens_seen=True,
    )
    for key in ("adam_beta1", "adam_beta2", "max_grad_norm", "neftune_noise_alpha", "label_smoothing_factor"):
        if c.get(key) is not None:
            values[key] = c[key]
    if "warmup_ratio" in inspect.signature(arguments).parameters and c.get("warmup_ratio") is not None:
        values.update(warmup_steps=0, warmup_ratio=c["warmup_ratio"])
    values.update(additions)

    commit = getattr(getattr(model, "config", None), "_commit_hash", None)
    asynchronous = cuda and bool(c.get("async_checkpoint"))
    if asynchronous:
        from unsloth.models._async_checkpoint import wait_for_async_checkpoint

    class Events(tf.TrainerCallback):
        stopped = False
        best = float("inf")
        stale = 0

        pending_step = None

        def validate_weights(self):
            if structured:
                return
            for name, param in model.named_parameters():
                if not param.requires_grad or not param.is_floating_point():
                    continue
                for block in param.detach().reshape(-1).split(1 << 20):
                    if not torch.isfinite(block).all():
                        raise ValueError(f"训练权重包含非有限值，已停止写入：{name}")

        def publish_checkpoint(self, step):
            folder = path / f"checkpoint-{step}"
            if not full and not gguf:
                pin_adapter_base(folder, c.get("_original_model", source), commit, c.get("model_subfolder"))
            (folder / "bq_state.json").write_text(
                json.dumps(
                    {
                        "model": c["model_name"],
                        "step": step,
                        "world_size": c.get("world_size", 1),
                        "backend": backend,
                        "decision": structured,
                    }
                )
            )
            emit("checkpoint", step=step)

        def flush_checkpoint(self):
            if self.pending_step is not None:
                # Let the write overlap the next training step. Never expose
                # an in-flight checkpoint as resumable to the Go scheduler.
                wait_for_async_checkpoint(runner)
                self.publish_checkpoint(self.pending_step)
                self.pending_step = None

        from offload import OffloadMeter

        meter = OffloadMeter()

        def on_step_end(self, args, state, control, **kwargs):
            if cuda:
                snapshot = self.meter.sample(
                    model, kwargs.get("optimizer"), state.global_step, state.global_step == state.max_steps
                )
                if snapshot is not None:
                    emit("offload", **snapshot)
            self.flush_checkpoint()
            self.stopped = (path / ".stop").exists()
            if distributed:
                # A stop arriving between two callbacks must take effect at
                # the same step on every rank, including a checkpoint save.
                flag = torch.tensor([int(self.stopped)], device=args.device)
                torch.distributed.broadcast(flag, src=0)
                self.stopped = bool(flag.item())
            if self.stopped:
                control.should_training_stop = True
            if self.stopped or state.global_step == state.max_steps:
                control.should_save = True
            if control.should_save:
                self.validate_weights()
            return control

        def on_log(self, args, state, control, logs=None, **kwargs):
            for key in ("loss", "eval_loss"):
                if key in (logs or {}) and not math.isfinite(float(logs[key])):
                    raise ValueError("训练或验证损失含非有限值，请降低学习率并检查训练数据")
            point = {
                k: float(v) for k, v in (logs or {}).items() if isinstance(v, (int, float)) and math.isfinite(v)
            }
            if "loss" not in point and "eval_loss" not in point:
                return
            keys = ("loss", "grad_norm", "learning_rate", "epoch", "eval_loss")
            metrics = {key: point[key] for key in keys if key in point}
            if method:
                metrics["rl_metrics"] = {k: v for k, v in point.items() if k not in keys}
            emit(
                "progress",
                step=state.global_step,
                total_steps=state.max_steps,
                num_tokens=getattr(state, "num_input_tokens_seen", 0),
                **metrics,
            )

        def on_evaluate(self, args, state, control, metrics=None, **kwargs):
            if metrics and "eval_loss" in metrics and c.get("early_stopping_patience"):
                score = metrics["eval_loss"]
                self.stale = self.stale + 1 if score >= self.best else 0
                self.best = min(score, self.best)
                if self.stale >= c["early_stopping_patience"]:
                    self.validate_weights()
                    control.should_training_stop = control.should_save = True
            return control

        def on_save(self, args, state, control, **kwargs):
            if distributed:
                torch.distributed.barrier()
                if local_rank != 0:
                    return
            if asynchronous:
                self.pending_step = state.global_step
            else:
                self.publish_checkpoint(state.global_step)

    events = Events()
    special_optimizer = c.get("optim") in ("muon_8bit", "adamw_4bit_unsloth")
    if cuda and (special_optimizer or c.get("qat_distill")):
        if vision or method or audio or decision or embedding:
            raise ValueError("此优化器或 QAT 自蒸馏只适用于文本监督微调")
        from unsloth import UnslothTrainer, UnslothTrainingArguments

        trainer = UnslothTrainer
        args = UnslothTrainingArguments(**supported(tf.TrainingArguments, values))
        # Rows are already tokenized, packed and masked by the shared dataset mapper.
        args.dataset_kwargs = {"skip_prepare_dataset": True}
        args.packing = False
        args.max_length = c.get("max_seq_length", 2048)
    else:
        args = arguments(**supported(arguments, values))
    runner = trainer(
        model=model,
        args=args,
        train_dataset=data,
        eval_dataset=valid,
        processing_class=tok,
        callbacks=[events],
        **extra,
    )
    if cuda and c.get("nvtx_ranges"):
        from unsloth.utils.nvtx_ranges import maybe_install_nvtx_ranges

        maybe_install_nvtx_ranges(runner)
    configure_rates(runner, c)
    emit("phase", phase="training", message="正在训练")
    runner.train(resume_from_checkpoint=c.get("resume_from_checkpoint") or None)
    events.flush_checkpoint()
    emit("phase", phase="finalizing", message="正在保存模型")
    if structured:
        save_decision(model, tok, path, full)
    else:
        runner.save_model(str(path))
    if local_rank == 0:
        if not structured:
            tok.save_pretrained(path)
        if not full and not gguf:
            pin_adapter_base(path, c.get("_original_model", source), commit, c.get("model_subfolder"))
    return dict(stopped=events.stopped)
