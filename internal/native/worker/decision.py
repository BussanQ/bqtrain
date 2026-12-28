"""Structured decisions with Unsloth and the separately installed Laya package."""

from pathlib import Path
from tempfile import TemporaryDirectory

from convert import ADAPTER_FILES, TOKENIZER_FILES

HEAD_FILES = {
    "joint_head.safetensors",
    "joint_head_config.json",
    "unsloth_decision_config.json",
    "kev_head.safetensors",
    "kev_config.json",
}


def standalone_laya(required=True):
    # The torch and MLX frontends bind the optional dependency under
    # different module names. Limit the binding to this disposable worker.
    import sys

    try:
        import laya
        import laya.common
    except ImportError:
        if required:
            raise ImportError("该决策模型需要独立安装 laya==0.3.5") from None
        return False
    for name in (
        "unsloth._decision_common",
        "unsloth._decision_mlx",
        "unsloth.models._decision_common",
        "unsloth.models.decision",
    ):
        module = sys.modules.get(name)
        if module is not None and hasattr(module, "_laya"):
            module._laya = lambda: laya
    return True


def load_decision(loader, c, source, checkpointing, full):
    head = c["decision_head"]
    standalone_laya(required=head in ("laya", "d1"))
    options = dict(
        model_name=source,
        subfolder=c.get("model_subfolder") or None,
        max_seq_length=c.get("max_seq_length", 2048),
        full_finetuning=full,
        use_gradient_checkpointing=checkpointing,
        random_state=c.get("random_seed", 3407),
        load_in_4bit=bool(c.get("load_in_4bit")) and not full and head not in ("d1", "laya"),
        local_files_only=Path(source).is_absolute(),
    )
    if head not in ("clef_checkpoint", "laya"):
        options["decision_head"] = head
    if head == "clef" and c.get("decision_head_width"):
        options["head_width"] = c["decision_head_width"]
    model, tok = loader.from_pretrained(**options)
    if not full:
        model = loader.get_peft_model(
            model,
            r=c.get("lora_r", 16),
            lora_alpha=c.get("lora_alpha", 16),
            lora_dropout=c.get("lora_dropout", 0),
            use_rslora=bool(c.get("use_rslora")),
            target_modules="all-linear" if head == "laya" else (c.get("target_modules") or "all-linear"),
            use_gradient_checkpointing=checkpointing,
            random_state=c.get("random_seed", 3407),
        )
    if head == "laya":
        object.__setattr__(model, "_bq_laya", True)
    return model, tok


def decision_dataset(loader, data, tok, model):
    def records():
        for row in data:
            # These are structured text rows. Do not pass arbitrary auxiliary
            # columns (e.g. media paths in remote datasets) to the loader.
            yield {k: v for k, v in row.items() if k in ("state", "questions", "gold", "answers")}

    items, report = loader.build_dataset(records(), tok, model)
    if not items or report.get("skipped"):
        raise ValueError(report.get("reason") or "请检查决策数据的 state、questions 和 gold 字段")
    return items


def save_decision(model, tok, out, full):
    # A library's merged saver can copy ancillary data from the base folder.
    # Only move model artifacts into the run and never replace checkpoints.
    laya_model = (Path(getattr(model, "_unsloth_source", ".")) / "rl_agent_config.json").is_file() or getattr(
        model, "_bq_laya", False
    )
    with TemporaryDirectory(dir=out, prefix=".decision-") as temporary:
        if laya_model or full or model.decision_config.get("layout") == "d1":
            model.save_pretrained_merged(temporary, tok)
        else:
            model.save_pretrained(temporary, tok)
        if laya_model:
            source = Path(temporary)
            for name in [
                "rl_agent_config.json",
                "model.safetensors",
                "encoder/config.json",
                *("tokenizer/" + token for token in TOKENIZER_FILES),
            ]:
                src = source / name
                if src.is_file() and not src.is_symlink() and not src.parent.is_symlink():
                    dest = out / name
                    dest.parent.mkdir(exist_ok=True)
                    src.replace(dest)
            if not all(
                (out / k).is_file()
                for k in [
                    "rl_agent_config.json",
                    "encoder/config.json",
                    "model.safetensors",
                    "tokenizer/tokenizer.json",
                ]
            ):
                raise ValueError("Laya 权重、编码器或分词器不完整")
            return
        names = {
            *TOKENIZER_FILES,
            *ADAPTER_FILES,
            *HEAD_FILES,
            "model.safetensors.index.json",
            "config.json",
            "generation_config.json",
            "LICENSE",
        }
        for f in Path(temporary).iterdir():
            if f.is_file() and not f.is_symlink() and (f.name in names or f.match("model*.safetensors")):
                f.replace(out / f.name)
    if not (out / "unsloth_decision_config.json").is_file():
        raise ValueError("未生成决策模型配置")


def score(config, backend):
    from unsloth import FastDecisionModel

    scoring = standalone_laya(required=config.get("layout") in ("laya", "d1"))
    model, tok = FastDecisionModel.from_pretrained(
        model_name=config["model_name"],
        local_files_only=True,
        load_in_4bit=False,
        use_gradient_checkpointing=False,
        max_seq_length=config["max_seq_length"],
    )
    if scoring:
        answers = FastDecisionModel.predict(
            model,
            tok,
            config["state"],
            config["questions"],
            images=config.get("images") or None,
            audio=config.get("audio") or None,
        )
        if (
            isinstance(answers, dict)
            and isinstance(answers.get("answers"), dict)
            and set(answers["answers"]) == set(config["questions"])
            and "usage" in answers
        ):
            return {"answers": answers["answers"], "usage": answers["usage"]}
        return {"answers": answers}
    if len(config["questions"]) != 1 or config.get("images") or config.get("audio"):
        raise ValueError("多问题和媒体决策需要独立的 laya==0.3.5")
    question = next(iter(config["questions"].values()))
    questions = {"choice": question}
    if backend == "mlx":
        from unsloth_zoo.mlx import decision

        pipeline = model._unsloth_pipeline
        encoded = decision.clef_training_item(
            pipeline, config["state"], questions, max_length=config["max_seq_length"]
        )
        input_tokens = len(encoded.get("input_ids", ())) if isinstance(encoded, dict) else 0
        labels = decision.clef_option_keys(pipeline, question)
        values = decision.clef_logits(model, [encoded])[0][0].tolist()
    else:
        import torch
        from unsloth.models.clef import collate_records, encode_record

        tok = getattr(tok, "tokenizer", tok)
        record = encode_record(
            tok, {"state": config["state"], "questions": questions}, max_length=config["max_seq_length"]
        )
        input_tokens = len(record.input_ids)
        labels = record.questions[0].option_ids
        inputs = collate_records([record], tok.pad_token_id, next(model.parameters()).device)
        model.eval()
        with torch.no_grad():
            logits, _ = model(
                input_ids=inputs["input_ids"],
                attention_mask=inputs["attention_mask"],
                records=inputs["records"],
            )
        values = logits[0, : len(labels)].float().cpu().tolist()
    return {"logits": dict(zip(labels, values, strict=True)), "usage": {"input_tokens": input_tokens}}
