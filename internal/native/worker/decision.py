"""Structured decision training via the Unsloth library's Clef API."""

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


def load_decision(loader, c, source, checkpointing, full):
    head = c["decision_head"]
    options = dict(
        model_name=source,
        subfolder=c.get("model_subfolder") or None,
        max_seq_length=c.get("max_seq_length", 2048),
        full_finetuning=full,
        use_gradient_checkpointing=checkpointing,
        random_state=c.get("random_seed", 3407),
        load_in_4bit=bool(c.get("load_in_4bit")) and not full and head != "d1",
        local_files_only=Path(source).is_absolute(),
    )
    if head != "clef_checkpoint":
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
            target_modules=c.get("target_modules") or "all-linear",
            use_gradient_checkpointing=checkpointing,
            random_state=c.get("random_seed", 3407),
        )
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
    with TemporaryDirectory(dir=out, prefix=".decision-") as temporary:
        if full or model.decision_config.get("layout") == "d1":
            model.save_pretrained_merged(temporary, tok)
        else:
            model.save_pretrained(temporary, tok)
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
    # Request raw scores directly. Do not call calibration or serving helpers
    # that rely on the separate bundled decision-server implementation.
    from unsloth import FastDecisionModel

    model, tok = FastDecisionModel.from_pretrained(
        model_name=config["model_name"],
        local_files_only=True,
        load_in_4bit=False,
        use_gradient_checkpointing=False,
        max_seq_length=config["max_seq_length"],
    )
    question = config["question"]
    questions = {"choice": question}
    if backend == "mlx":
        from unsloth_zoo.mlx import decision

        pipeline = model._unsloth_pipeline
        encoded = decision.clef_training_item(
            pipeline, config["state"], questions, max_length=config["max_seq_length"]
        )
        labels = decision.clef_option_keys(pipeline, question)
        values = decision.clef_logits(model, [encoded])[0][0].tolist()
    else:
        import torch
        from unsloth.models.clef import collate_records, encode_record

        tok = getattr(tok, "tokenizer", tok)
        record = encode_record(
            tok, {"state": config["state"], "questions": questions}, max_length=config["max_seq_length"]
        )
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
    return {"logits": dict(zip(labels, values, strict=True))}
