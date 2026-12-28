"""Translate validated options into Unsloth library arguments, without importing CUDA."""


def loader_options(c, source, gguf, full, checkpointing, local_rank):
    options = dict(
        model_name=source,
        max_seq_length=c.get("max_seq_length", 2048),
        full_finetuning=full,
        trust_remote_code=bool(c.get("_reviewed")),
        load_in_4bit=bool(not full and c.get("load_in_4bit")),
        device_map={"": local_rank},
        use_gradient_checkpointing=checkpointing,
    )
    adapter = {}
    if gguf:
        options.update(gguf_file=gguf, load_in_4bit=False)
    if c.get("qat_scheme"):
        options["load_in_4bit"] = False
        if full:
            options["qat_scheme"] = c["qat_scheme"]
        else:
            # LoRA QAT is applied only after the adapters have been attached.
            adapter["qat_scheme"] = c["qat_scheme"]
            if c.get("qat_distill"):
                adapter["qat_distill"] = c["qat_distill"]
    precision = c.get("lora_base_precision", "default")
    if precision in ("fp8", "fp8_block"):
        options.update(load_in_fp8=True if precision == "fp8" else "block", load_in_4bit=False)
    elif precision == "fp8_lora":
        options.update(float8_training=True, load_in_4bit=False)
    elif precision != "default":
        raise ValueError("当前训练库未启用此 LoRA 基座精度")
    if full and c.get("full_finetuning_precision") == "int8":
        options.update(float8_training="int8", load_in_4bit=False)
    if c.get("offload_layers") is not None:
        options["offload_layers"] = c["offload_layers"]
        if c["offload_layers"]:
            options["prefetch_depth"] = c.get("prefetch_depth", 2)
    selected = c.get("gpu_ids") or [0]
    if c.get("parallel_mode") in (None, "", "auto", "single", "layer_split", "device_map"):
        limits = c.get("offload_vram_gb_per_device") or []
        budgets = [limits[i] if i < len(limits) else c.get("offload_vram_gb") for i in selected]
        memory = {i: f"{max(1, int(limit * 1024))}MiB" for i, limit in enumerate(budgets) if limit}
        if len(selected) > 1 or memory:
            options["device_map"] = "unsloth"
        if memory:
            options["device_map_planner_kwargs"] = {"max_memory": memory}
    return options, adapter
