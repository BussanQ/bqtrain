"""Build a source archive from an explicit allow-list, or refresh bundled notices."""

import argparse
import hashlib
import os
import shutil
import struct
import tempfile
import json
from pathlib import Path
import subprocess
from zipfile import ZIP_DEFLATED, ZipFile, ZipInfo

ROOT = Path(__file__).resolve().parents[1]
PUBLIC = ROOT / "frontend" / "public"
OUT = ROOT / "build" / "bin"


def notices():
    """Collect the union of desktop and service modules on all supported hosts."""

    def go(*args, **env):
        return subprocess.check_output(["go", *args], cwd=ROOT, env={**os.environ, **env}, text=True).strip()

    items = [
        "BQTrain · 第三方组件与许可声明",
        "下列文本来自构建所用的 Go 组件和前端依赖，部分组件仅供构建使用。",
        "Python、训练库（包括 Unsloth 和 MLX）、llama.cpp 和模型权重另行获取，不包含在桌面安装包中。",
        "使用外部组件和模型时，请遵守各项目或模型随附的许可条款。",
        "BQTrain · Third-party notices",
        "Includes Go and frontend dependencies for the desktop app and service.",
        "Python, training libraries, llama.cpp and model weights are obtained separately under their own licenses.",
    ]
    groups = {}

    def record(text, source):
        groups.setdefault(text.strip(), []).append(source)

    def collect(source, folder):
        files = [
            f
            for f in folder.iterdir()
            if f.is_file()
            and f.name.lower().startswith(("license", "licence", "notice", "copying", "thirdpartynotice"))
        ]
        if not files:
            raise FileNotFoundError(f"No notice found for {source}")
        if (folder / "licenses").is_dir():
            files.extend(f for f in (folder / "licenses").iterdir() if f.is_file())
        for path in sorted(files):
            record(path.read_text(encoding="utf-8-sig"), f"{source} · {path.relative_to(folder)}")

    go_root = Path(go("env", "GOROOT"))
    license_file = go_root / "LICENSE"
    if not license_file.is_file() and go_root.name == "libexec":
        license_file = go_root.parent / "LICENSE"
    record(license_file.read_text(), "Go " + go("env", "GOVERSION").removeprefix("go"))
    modules = set()
    for target, arch in [("darwin", "arm64"), ("windows", "amd64"), ("linux", "amd64")]:
        tags = "desktop,production"
        if target == "linux":
            tags += ",webkit2_41"
        if target == "windows":
            tags += ",wv2runtime.download"
        template = "{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Version}}\t{{.Dir}}{{end}}{{end}}"
        deps = go(
            "list",
            "-deps",
            "-tags",
            tags,
            "-f",
            template,
            ".",
            "./cmd/bqtraind",
            GOOS=target,
            GOARCH=arch,
            CGO_ENABLED="1",
        )
        for row in deps.splitlines():
            if row:
                name, version, directory = row.split("\t", 2)
                if not directory:
                    raise ValueError(f"Missing module directory for {name} {version}")
                modules.add((name, version, directory))
    for name, version, directory in sorted(modules):
        collect(f"{name} {version}", Path(directory))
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
    build/appicon.png build/darwin/Info.dev.plist build/darwin/Info.plist build/windows/wails.exe.manifest
    frontend/package.json frontend/package-lock.json frontend/index.html
    frontend/.prettierrc.json frontend/tsconfig.json frontend/vite.config.ts frontend/ui-labels.mjs
    frontend/public/mark.svg frontend/public/third-party.txt
    """.split()
    paths = [ROOT / path for path in fixed]
    for pattern in (
        "*.go",
        "*.m",
        "cmd/bqtraind/*.go",
        "internal/agentcli/*.go",
        "internal/desktopprofile/*.go",
        "internal/transfer/*.go",
        "frontend/*.go",
        "internal/hostenv/*.go",
        "internal/workbench/*.go",
        "internal/browse/*.go",
        "internal/recognize/*.go",
        "internal/isolate/*.go",
        "internal/engines/*.go",
        "internal/desktopctl/*.go",
        "internal/desktopctl/*.m",
        "internal/recognize/*.m",
        "internal/gateway/*.go",
        "internal/native/*.go",
        "internal/recipe/*.go",
        "internal/native/*.py",
        "internal/native/worker/*.py",
        "internal/native/editor_adapters/*.py",
        "internal/native/editor_adapters/*.gd",
        "internal/native/editor_adapters/*.cfg",
        "internal/native/editor_adapters/*.cs",
        "internal/native/editor_adapters/*.lua",
        "internal/native/*.json",
        "scripts/*.py",
        "scripts/*.cjs",
        "docs/*.md",
        "frontend/tests/*.mjs",
        "frontend/src/**/*.ts",
        "frontend/src/**/*.vue",
        "frontend/src/**/*.css",
        "frontend/src/locales/*.json",
        "frontend/src/help/*.md",
        "frontend/src/**/*.mjs",
        "frontend/src/**/*.mts",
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
    checksum_file(package)


def checksum_file(package):
    digest = hashlib.sha256()
    with package.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1 << 20), b""):
            digest.update(chunk)
    package.with_suffix(".zip.sha256").write_text(f"{digest.hexdigest()}  {package.name}\n", encoding="ascii")


def validate_binary(binary, platform, arch, desktop):
    if not binary.is_file() or binary.is_symlink():
        raise FileNotFoundError(binary)
    info = subprocess.check_output(["go", "version", "-m", str(binary)], text=True)
    rows = [line.split() for line in info.splitlines()]
    settings = dict(
        row[1].split("=", 1) for row in rows if len(row) >= 2 and row[0] == "build" and "=" in row[1]
    )
    target = "bqtrain" if desktop else "bqtrain/cmd/bqtraind"
    if ["path", target] not in rows:
        raise ValueError(f"Unexpected binary at {binary}, expected {target}")
    for name, want in (("GOOS", platform), ("GOARCH", arch), ("CGO_ENABLED", "1")):
        if settings.get(name) != want:
            raise ValueError(f"{binary} must have {name}={want}")
    if desktop and "production" not in settings.get("-tags", "").split(","):
        raise ValueError("Desktop build is missing the production tag")
    if platform == "windows":
        # Some cross-linkers ignore -mwindows. A console desktop executable
        # leaves an extra window open and interferes with background startup.
        with binary.open("rb") as stream:
            stream.seek(0x3C)
            pe = struct.unpack("<I", stream.read(4))[0]
            stream.seek(pe)
            if stream.read(4) != b"PE\x00\x00":
                raise ValueError(f"Missing PE header in {binary}")
            stream.seek(pe + 24 + 68)
            subsystem = struct.unpack("<H", stream.read(2))[0]
            if subsystem != (2 if desktop else 3):
                raise ValueError(f"Wrong Windows subsystem for {binary}")
            if desktop:
                stream.seek(pe + 24 + 112 + 16)
                if 0 in struct.unpack("<II", stream.read(8)):
                    raise ValueError(f"Missing Windows desktop resources in {binary}")
                if b">true</longPathAware>" not in binary.read_bytes():
                    raise ValueError(f"Missing long path support in {binary}")
    print(f"Verified {binary.name} ({platform}/{arch})")


def release(platform, arch, component, folder):
    system = {"darwin": "macOS", "linux": "Linux", "windows": "Windows"}[platform]
    executable = ".exe" if platform == "windows" else ""
    desktop = component == "desktop"
    name = "BQTrain" if desktop else "bqtraind"
    package = OUT / f"{name}-{system}-{arch}.zip"
    is_bundle = desktop and platform == "darwin"
    bundle = folder / "BQTrain.app"
    program = bundle / "Contents/MacOS/BQTrain" if is_bundle else folder / (name + executable)
    validate_binary(program, platform, arch, desktop)
    OUT.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=OUT) as directory:
        temp = Path(directory) / package.name
        if is_bundle:
            subprocess.run(["plutil", "-lint", bundle / "Contents/Info.plist"], check=True)
            subprocess.run(["codesign", "--verify", "--deep", "--strict", bundle], check=True)
            subprocess.run(["ditto", "-c", "-k", "--keepParent", "--sequesterRsrc", bundle, temp], check=True)
        else:
            entries = [
                (program, program.name),
                (ROOT / "LICENSE", "LICENSE"),
                (ROOT / "README.md", "README.md"),
                (PUBLIC / "third-party.txt", "third-party.txt"),
                (ROOT / "frontend/src/help/en.md", "docs/quick-start.en.md"),
                (ROOT / "frontend/src/help/zh-CN.md", "docs/quick-start.zh-CN.md"),
            ]
            entries.extend((p, f"docs/{p.name}") for p in sorted((ROOT / "docs").glob("*.md")))
            if desktop and platform == "linux":
                entries.append((ROOT / "build/appicon.png", "BQTrain.png"))
            with ZipFile(temp, "w") as archive:
                for path, relative in entries:
                    if not path.is_file() or path.is_symlink():
                        raise ValueError(f"Not a regular release file: {path}")
                    entry = ZipInfo(f"{name}/{relative}")
                    entry.create_system = 3
                    entry.external_attr = (0o100755 if path == program else 0o100644) << 16
                    entry.compress_type = ZIP_DEFLATED
                    with path.open("rb") as source_stream, archive.open(entry, "w") as output:
                        shutil.copyfileobj(source_stream, output, 1 << 20)
        with ZipFile(temp) as archive:
            if archive.testzip() is not None:
                raise ValueError(f"Damaged archive {package.name}")
        temp.replace(package)
    checksum_file(package)
    print(f"Packaged {package.relative_to(ROOT)}")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["notices", "source", "package"])
    parser.add_argument("--platform", choices=["darwin", "linux", "windows"])
    parser.add_argument("--arch", choices=["amd64", "arm64"])
    parser.add_argument("--bin-dir", type=Path, default=OUT)
    parser.add_argument("--component", choices=["both", "desktop", "service"], default="both")
    options = parser.parse_args()
    if options.action == "package":
        if not options.platform or not options.arch:
            parser.error("package requires --platform and --arch")
        parts = ("desktop", "service") if options.component == "both" else (options.component,)
        for component in parts:
            release(options.platform, options.arch, component, options.bin_dir.resolve())
    else:
        (notices if options.action == "notices" else source)()
