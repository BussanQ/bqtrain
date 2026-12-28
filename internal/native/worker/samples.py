"""The preview and both text backends use the same chat rendering and masks."""

import itertools
import json
from pathlib import Path
from tempfile import TemporaryDirectory


def model_path(c):
    return c.get("model_local_path") or c["model_name"]


def gguf_location(c):
    repo = c.get("_gguf_dir")
    if not repo:
        return model_path(c), None
    if c.get("_gguf_file"):
        return repo, c["_gguf_file"]
    import re

    from huggingface_hub import HfApi

    choice = c.get("gguf_variant", "").casefold()
    found = []
    for filename in HfApi().list_repo_files(repo):
        name = filename.casefold()
        if not name.endswith(".gguf") or "mmproj" in name or re.search(r"-\d+-of-\d+\.gguf$", name):
            continue
        if not choice or name == choice or re.search(r"(?:^|[._/-])" + re.escape(choice) + r"(?=[.-])", name):
            found.append(filename)
    if len(found) != 1:
        raise ValueError("请指定一个确切的 GGUF 文件名或量化版本")
    return repo, found[0]


def s3_files(fs, bucket, prefix):
    formats = {
        ".parquet": "parquet",
        ".csv": "csv",
        ".tsv": "tsv",
        ".txt": "text",
        ".json": "json",
        ".jsonl": "json",
    }
    prefix = prefix.lstrip("/")
    if not prefix.endswith("/") and Path(prefix).suffix.lower() in formats:
        # Exact keys do not require ListBucket permission.
        keys = [bucket + "/" + prefix]
    else:
        keys = sorted(
            key
            for key in fs.find(bucket, prefix=prefix)
            if key.startswith(bucket + "/" + prefix) and Path(key).suffix.lower() in formats
        )
    if not keys:
        raise ValueError("在 S3 前缀下没有找到可训练的数据文件")
    loaders = {formats[Path(key).suffix.lower()] for key in keys}
    if len(loaders) != 1:
        raise ValueError("S3 前缀包含多种文件格式，请缩小范围或指定单个对象")
    return loaders.pop(), keys


def s3_dataset(settings):
    from datasets import load_dataset
    from s3fs import S3FileSystem

    options = {"client_kwargs": {"region_name": settings.get("region") or "us-east-1"}}
    if not settings.get("use_iam_role", True):
        options.update(key=settings["access_key_id"], secret=settings["secret_access_key"])
    fs = S3FileSystem(**options)
    loader, keys = s3_files(fs, settings["bucket"], settings.get("prefix", ""))
    # Keep credentials out of dataset metadata and caches. Only generated
    # filenames enter the isolated worker directory, never remote paths.
    with TemporaryDirectory(dir=Path(__file__).parent) as temp:
        files = []
        for i, key in enumerate(keys):
            local = str(Path(temp) / (str(i) + Path(key).suffix.lower()))
            fs.get_file(key, local)
            files.append(local)
        opts = {"sep": "\t"} if loader == "tsv" else {}
        return load_dataset("csv" if loader == "tsv" else loader, data_files=files, split="train", **opts)


def dataset(c, evaluation=False):
    from datasets import concatenate_datasets, load_dataset

    local = c.get("local_eval_datasets" if evaluation else "local_datasets")
    if c.get("_splits"):
        local = c["_splits"].get("eval_split" if evaluation else "train_split")
    stream = bool(c.get("dataset_streaming"))
    split = (c.get("eval_split") if evaluation else c.get("train_split")) or "train"
    if local:
        parts = []
        for path in local:
            if Path(path).is_dir():
                path = str(Path(path) / "parquet-files" / "*.parquet")
            ext = Path(path).suffix.lstrip(".").lower()
            loader = {"jsonl": "json", "tsv": "csv", "txt": "text"}.get(ext, ext)
            opts = {"sep": "\t"} if ext == "tsv" else {}
            parts.append(load_dataset(loader, data_files=path, split="train", streaming=stream, **opts))
        ds = concatenate_datasets(parts) if len(parts) > 1 else parts[0]
    elif c.get("s3_config"):
        ds = s3_dataset(c["s3_config"])
    else:
        name = c.get("dataset_local_path") or c["hf_dataset"]
        revision = c.get("_verified_dataset_revision")
        options = {"revision": revision} if revision else {}
        ds = load_dataset(name, c.get("subset") or None, split=split, streaming=stream, **options)
    if not evaluation:
        start = c.get("dataset_slice_start") or 0
        end = c.get("dataset_slice_end")
        if start or end is not None:
            if stream:
                ds = ds.skip(start)
                if end is not None:
                    ds = ds.take(max(0, end + 1 - start))
            else:
                ds = ds.select(range(start, min(len(ds), end + 1 if end is not None else len(ds))))
    return ds


def datasets_for(c):
    train = dataset(c)
    valid = None
    if c.get("eval_steps"):
        if c.get("local_eval_datasets") or c.get("eval_split"):
            valid = dataset(c, True)
        elif not c.get("dataset_streaming") and len(train) > 1:
            parts = train.train_test_split(test_size=0.1, seed=c.get("random_seed", 3407))
            train, valid = parts["train"], parts["test"]
        else:
            raise ValueError("验证需要独立验证集或至少两行样本")
    return train, valid


def messages(row, c):
    mapping = c.get("custom_format_mapping") or {}
    mapped = {
        role: row[col] for col, role in mapping.items() if not col.startswith("__") and role and col in row
    }
    row = mapped or row
    fixed = mapping.get("__system_prompt")
    turns = row.get("messages") or row.get("conversations") or row.get("chat")
    if isinstance(turns, str):
        turns = json.loads(turns)
    if turns:
        roles = {"human": "user", "gpt": "assistant", "input": "user", "output": "assistant"}
        dialog = []
        for turn in turns:
            role = turn.get("role") or turn.get("from")
            dialog.append({"role": roles.get(role, role), "content": turn.get("content", turn.get("value"))})
    else:

        def first(*keys):
            return next((row[key] for key in keys if row.get(key) is not None), None)

        question = first("instruction", "user", "question", "prompt", "query", "input", "问题")
        answer = first("output", "assistant", "answer", "response", "completion", "label", "答案")
        if question is None or answer is None:
            return []
        if row.get("instruction") and row.get("input"):
            question = str(question) + "\n" + str(row["input"])
        answer = (mapping.get("__label_mapping") or {}).get(str(answer), answer)
        dialog = [{"role": "user", "content": str(question)}, {"role": "assistant", "content": str(answer)}]
        fixed = fixed or row.get("system")
    if fixed:
        dialog = [{"role": "system", "content": fixed}] + [x for x in dialog if x["role"] != "system"]
    return dialog


def tokens(row, c, tokenizer):
    raw = c.get("is_cpt") or c.get("training_type") == "Continued Pretraining" or c.get("format_type") == "raw"
    turns = [] if raw else messages(row, c)
    mask = bool(turns and c.get("train_on_completions"))
    if turns:

        def render(dialog, prompt=False):
            if tokenizer.chat_template:
                return tokenizer.apply_chat_template(dialog, tokenize=False, add_generation_prompt=prompt)
            text = "".join(f"{x['role']}: {x['content']}\n" for x in dialog)
            return text + ("assistant: " if prompt else tokenizer.eos_token or "")

        text = render(turns)
        ids = tokenizer.encode(text, add_special_tokens=False)
    else:
        text = row.get("text") or row.get("content") or row.get("sentence")
        if not text and len(row) == 1:
            text = next(iter(row.values()))
        if not isinstance(text, str) or not text:
            raise ValueError("无法提取训练文本，请检查数据格式和列映射")
        ids = tokenizer.encode(text)
        if tokenizer.eos_token_id is not None and ids[-1:] != [tokenizer.eos_token_id]:
            ids.append(tokenizer.eos_token_id)
    labels = list(ids)
    if mask:
        labels = [-100] * len(ids)
        for i, turn in enumerate(turns):
            if turn["role"] != "assistant":
                continue
            prefix = render(turns[:i], True)
            response = render(turns[: i + 1])
            start = len(tokenizer.encode(prefix, add_special_tokens=False))
            end = len(tokenizer.encode(response, add_special_tokens=False))
            if not text.startswith(prefix):
                content = str(turn["content"])
                pos = response.rfind(content)
                if pos < 0:
                    raise ValueError("模型模板不支持仅训练回复，请关闭此选项")
                start = len(tokenizer.encode(response[:pos], add_special_tokens=False))
            labels[start:end] = ids[start:end]
    limit = c.get("max_seq_length", 2048)
    return ids[:limit], labels[:limit], text, len(ids)


def preview(c):
    from transformers import AutoTokenizer

    source, gguf = gguf_location(c)
    tok = AutoTokenizer.from_pretrained(
        source, trust_remote_code=bool(c.get("_reviewed")), **({"gguf_file": gguf} if gguf else {})
    )
    n = min(max(1, c.get("num_samples", 3)), 12)
    source = [{"text": c["text"]}] if c.get("text") else dataset(c)
    if c.get("seed") and hasattr(source, "shuffle"):
        source = source.shuffle(seed=c["seed"])
    samples = []
    for row in itertools.islice(source, n):
        ids, labels, text, original = tokens(row, c, tok)
        hidden = labels.count(-100)
        if len(ids) > 32768:
            raise ValueError("分词预览上限为每条 32768 个词元，请缩短样本")
        samples.append(
            dict(
                input_ids=ids,
                text=text[:131072],
                num_tokens=len(ids),
                num_trained=len(ids) - hidden,
                num_hidden=hidden,
                truncated_from=original if original > len(ids) else None,
                tokens=[[v, tok.decode([v]), label != -100] for v, label in zip(ids, labels)],
            )
        )
    return dict(
        samples=samples,
        vocab_size=len(tok),
        bos_token=tok.bos_token,
        eos_token=tok.eos_token,
        final_format=c.get("format_type", "auto"),
        masking={"applied": any(s["num_hidden"] for s in samples)},
    )
