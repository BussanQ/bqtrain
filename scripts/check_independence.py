"""Check the runtime dependency boundary without importing compute libraries."""

import ast
import json
from pathlib import Path
import subprocess


ROOT = Path(__file__).resolve().parents[1]
TRAINING = ROOT / "internal/native/worker"
LIBRARY_IMPORTS = {
    "unsloth", "unsloth.FastLanguageModel", "unsloth.FastVisionModel",
    "unsloth.FastDecisionModel", "unsloth.DecisionTrainer",
    "unsloth.UnslothTrainer", "unsloth.UnslothTrainingArguments",
    "unsloth.models._async_checkpoint", "unsloth.models.reap", "unsloth.models.clef",
    "unsloth.utils.nvtx_ranges", "unsloth.parallel_env", "unsloth_zoo", "unsloth_zoo.mlx",
}


def worker_imports(tree):
    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            for item in node.names:
                yield item.name, node.lineno
        elif isinstance(node, ast.ImportFrom):
            yield node.module or "", node.lineno
            if node.module == "unsloth":
                for item in node.names:
                    yield "unsloth." + item.name, node.lineno
        elif isinstance(node, ast.Call) and node.args:
            func = getattr(node.func, "attr", getattr(node.func, "id", ""))
            first = node.args[0]
            if func in ("import_module", "__import__") and isinstance(first, ast.Constant):
                yield str(first.value), node.lineno


def main():
    problems = []
    workers = sorted((ROOT / "internal").rglob("*.py"))
    for source in workers:
        contents = source.read_text(encoding="utf-8")
        for module, line in worker_imports(ast.parse(contents, filename=str(source))):
            if module.startswith("unsloth") and (
                source.parent != TRAINING or module not in LIBRARY_IMPORTS
            ):
                problems.append(f"{source.relative_to(ROOT)}:{line} imports {module}")
    manifest = json.loads((ROOT / "frontend/package.json").read_text(encoding="utf-8"))
    for key in ("dependencies", "devDependencies", "optionalDependencies"):
        for name in manifest.get(key, {}):
            if "unsloth" in name.lower():
                problems.append(f"frontend depends on {name}")
    packages = subprocess.check_output(
        ["go", "list", "-deps", ".", "./cmd/bqtraind"], cwd=ROOT, text=True
    ).splitlines()
    for name in packages:
        if "unsloth" in name.lower():
            problems.append(f"Go application depends on {name}")
    if problems:
        raise SystemExit("\n".join(problems))
    print(
        f"Checked desktop, bqtraind, frontend dependencies and {len(workers)} Python sources without loading a model."
    )


if __name__ == "__main__":
    main()
