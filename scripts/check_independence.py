"""Check the runtime dependency boundary without importing compute libraries."""

import ast
import json
from pathlib import Path
import re
import subprocess


ROOT = Path(__file__).resolve().parents[1]
BAD_PACKAGE = re.compile(r"^(?:studio|unsloth[-_]studio|unsloth\.studio)(?:\.|$)", re.I)
BAD_CLI = re.compile(r'\bunsloth[\s" `,\x27]+studio\b', re.I)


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
            if BAD_PACKAGE.search(module):
                problems.append(f"{source.relative_to(ROOT)}:{line} imports {module}")
    for folder, suffix in [
        (ROOT, ".go"),
        (ROOT / "internal", ".go"),
        (ROOT / "cmd", ".go"),
        (ROOT / "internal", ".py"),
        (ROOT / "frontend/src", ".ts"),
        (ROOT / "frontend/src", ".vue"),
    ]:
        files = folder.glob("*.go") if folder == ROOT else folder.rglob("*" + suffix)
        for source in files:
            if source.name.endswith(("_test.go", ".test.ts")):
                continue
            for index, line in enumerate(source.read_text(encoding="utf-8").splitlines(), 1):
                if BAD_CLI.search(line) and ("exec." in line or "subprocess" in line or "Command" in line):
                    problems.append(f"{source.relative_to(ROOT)}:{index} launches an external studio command")
    manifest = json.loads((ROOT / "frontend/package.json").read_text(encoding="utf-8"))
    for key in ("dependencies", "devDependencies", "optionalDependencies"):
        for name in manifest.get(key, {}):
            if BAD_PACKAGE.search(name) or name.startswith("@unsloth/studio"):
                problems.append(f"frontend depends on {name}")
    packages = subprocess.check_output(
        ["go", "list", "-deps", ".", "./cmd/bqtraind"], cwd=ROOT, text=True
    ).splitlines()
    for name in packages:
        if name == "bqtrain/internal/studio" or name.startswith(
            ("bqtrain/internal/studio/", "github.com/unslothai/unsloth/studio")
        ):
            problems.append(f"Go application depends on {name}")
    if problems:
        raise SystemExit("\n".join(problems))
    print(
        f"Checked desktop, bqtraind, frontend dependencies and {len(workers)} Python sources without loading a model."
    )


if __name__ == "__main__":
    main()
