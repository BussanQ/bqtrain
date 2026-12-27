"""Build a source archive from an explicit allow-list, or refresh bundled notices."""
import argparse
import hashlib
import json
from pathlib import Path
import subprocess
from zipfile import ZIP_DEFLATED, ZipFile, ZipInfo

ROOT = Path(__file__).resolve().parents[1]
PUBLIC = ROOT / "frontend" / "public"
OUT = ROOT / "build" / "bin"


def notices():
    """Run after a desktop build when updating the lock files."""
    def go(*args):
        return subprocess.check_output(["go", *args], cwd=ROOT, text=True).strip()

    items = ["BQTrain · 第三方组件与许可声明",
             "下列文本来自构建所用的 Go 组件和前端依赖，部分组件仅供构建使用。",
             "Python、训练库（包括 Unsloth 和 MLX）、llama.cpp 和模型权重另行获取，不包含在桌面安装包中。",
             "使用外部组件和模型时，请遵守各项目或模型随附的许可条款。"]
    groups = {}

    def record(text, source):
        groups.setdefault(text.strip(), []).append(source)

    def collect(source, folder):
        files = [f for f in folder.iterdir() if f.is_file() and
                 f.name.lower().startswith(("license", "licence", "notice", "copying", "thirdpartynotice"))]
        if not files:
            raise FileNotFoundError(f"No notice found for {source}")
        if (folder / "licenses").is_dir():
            files.extend(f for f in (folder / "licenses").iterdir() if f.is_file())
        for path in sorted(files):
            record(path.read_text(encoding="utf-8-sig"), f"{source} · {path.relative_to(folder)}")

    binary = OUT / "BQTrain.app" / "Contents" / "MacOS" / "BQTrain"
    lines = go("version", "-m", str(binary)).splitlines()
    go_root = Path(go("env", "GOROOT"))
    license_file = go_root / "LICENSE"
    if not license_file.is_file() and go_root.name == "libexec":
        license_file = go_root.parent / "LICENSE"
    record(license_file.read_text(), "Go " + lines[0].rsplit("go", 1)[-1])
    modules = {s.partition("\t")[0]: s.partition("\t")[2]
               for s in go("list", "-m", "-f", "{{.Path}}\t{{.Dir}}", "all").splitlines()}
    for row in lines:
        fields = row.split()
        if fields and fields[0] == "dep":
            collect(f"{fields[1]} {fields[2]}", Path(modules[fields[1]]))
    lock = json.loads((ROOT / "frontend/package-lock.json").read_text())
    for key, data in sorted(lock["packages"].items()):
        if key and not data.get("dev"):
            name = key.rsplit("node_modules/", 1)[-1]
            collect(f"{name} {data['version']}", ROOT / "frontend" / key)
    for text, labels in groups.items():
        items.extend(["", "=" * 72, *labels, "", text])
    output = PUBLIC / "third-party.txt"
    output.write_text("\n".join(items) + "\n", encoding="utf-8")
    print(f"Recorded {sum(map(len, groups.values()))} notices")


def source():
    fixed = """
    .gitignore LICENSE Makefile README.md go.mod go.sum wails.json
    build/appicon.png build/darwin/Info.dev.plist build/darwin/Info.plist
    frontend/package.json frontend/package-lock.json frontend/index.html
    frontend/.prettierrc.json frontend/tsconfig.json frontend/vite.config.ts
    frontend/public/mark.svg frontend/public/third-party.txt
    """.split()
    paths = [ROOT / path for path in fixed]
    for pattern in (
        "*.go", "*.m", "internal/hostenv/*.go", "internal/gateway/*.go", "internal/native/*.go", "internal/recipe/*.go",
        "internal/native/*.py", "internal/native/worker/*.py", "internal/native/*.json",
        "scripts/*.py", "scripts/*.cjs", "docs/*.md", "frontend/tests/*.mjs",
        "frontend/src/**/*.ts", "frontend/src/**/*.vue", "frontend/src/**/*.css",
        "frontend/src/**/*.mjs", "frontend/src/**/*.mts",
    ):
        paths.extend(ROOT.glob(pattern))
    OUT.mkdir(parents=True, exist_ok=True)
    package = OUT / "BQTrain-source.zip"
    with ZipFile(package, "w", compression=ZIP_DEFLATED) as archive:
        for path in sorted(set(paths)):
            if not path.is_file() or path.is_symlink() or path.resolve() != path:
                raise ValueError(f"Expected a regular source file, got {path}")
            # Stable timestamps, no absolute file paths or extended attributes.
            relative = path.relative_to(ROOT).as_posix()
            entry = ZipInfo("BQTrain/" + relative)
            entry.create_system = 3
            entry.external_attr = 0o100644 << 16
            archive.writestr(entry, path.read_bytes(), compress_type=ZIP_DEFLATED, compresslevel=9)
    with ZipFile(package) as archive:
        if archive.testzip() is not None:
            raise ValueError("Damaged source archive")
        print(f"Archived {len(archive.infolist())} files to {package.relative_to(ROOT)}")
    checksum = hashlib.sha256(package.read_bytes()).hexdigest()
    package.with_suffix(".zip.sha256").write_text(f"{checksum}  {package.name}\n")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["notices", "source"])
    options = parser.parse_args()
    (notices if options.action == "notices" else source)()
