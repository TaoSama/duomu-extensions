#!/usr/bin/env python3
"""Build a local market package and the matching index."""

import argparse
import gzip
import hashlib
import json
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile

ROOT = Path(__file__).resolve().parents[1]
EXTENSIONS = ROOT / "extensions"
MANIFEST_NAME = "duomu-extension.json"
LEGACY_MANIFEST_NAME = "collie-extension.json"
DUOMU_MANIFEST_NAME = MANIFEST_NAME
INDEX_NAME = "duomu-marketplace.json"
LEGACY_INDEX_NAME = "collie-marketplace.json"
METADATA = (MANIFEST_NAME, "README.md", "icon.svg", "icon.LICENSE")
MAX_FILE_BYTES = 96 * (1 << 20)
MAX_PACKAGE_BYTES = 256 * (1 << 20)


def go_output(extension, *args):
    return subprocess.check_output(["go", *args], cwd=extension, text=True).strip()


def write_notices(extension, destination):
    modules = go_output(
        extension,
        "list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}}{{end}}{{end}}", "."
    ).splitlines()
    licenses = [("Go standard library", Path(go_output(extension, "env", "GOROOT")) / "LICENSE")]
    for module in sorted(set(filter(None, modules))):
        module_dir = Path(go_output(extension, "list", "-m", "-f", "{{.Dir}}", module))
        paths = [
            path for path in sorted(module_dir.iterdir())
            if path.is_file() and path.name.startswith(("LICENSE", "NOTICE", "COPYRIGHT"))
        ]
        if not paths:
            raise ValueError(f"No license file found for {module}")
        licenses.extend((module, path) for path in paths)
    with destination.open("wb") as out:
        for name, license_file in licenses:
            out.write(f"{name} - {license_file.name}\n\n".encode())
            out.write(license_file.read_bytes())
            out.write(b"\n\n")


def build_programs(extension, directory, commands):
    programs = {}
    for target, path in sorted(commands.items()):
        system, arch = target.split("-", 1)
        output = directory / path
        output.parent.mkdir(parents=True, exist_ok=True)
        env = dict(os.environ, CGO_ENABLED="0", GOOS=system, GOARCH=arch)
        subprocess.run(
            ["go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false",
             "-ldflags=-s -w -buildid=", "-o", output, "."],
            cwd=extension, env=env, check=True,
        )
        programs[path] = output
    return programs


def archive(path, files):
    total = sum(file.stat().st_size for file in files.values())
    if total > MAX_PACKAGE_BYTES:
        raise ValueError("Unpacked package exceeds the size limit")
    with path.open("wb") as output:
        with gzip.GzipFile(filename="", mode="wb", fileobj=output, mtime=0) as zipped:
            with tarfile.open(fileobj=zipped, mode="w", format=tarfile.USTAR_FORMAT) as tar:
                for name, file in sorted(files.items()):
                    info = tarfile.TarInfo(name)
                    info.size = file.stat().st_size
                    if info.size > MAX_FILE_BYTES:
                        raise ValueError(f"{name} exceeds the package file size limit")
                    info.mode = 0o755 if name.startswith("bin/") else 0o644
                    with file.open("rb") as contents:
                        tar.addfile(info, contents)


def read_manifest(extension):
    primary = extension / MANIFEST_NAME
    legacy = extension / LEGACY_MANIFEST_NAME
    if primary.is_file():
        manifest = json.loads(primary.read_text(encoding="utf-8"))
        if legacy.is_file() and json.loads(legacy.read_text(encoding="utf-8")) != manifest:
            raise ValueError(f"{extension.name}: {MANIFEST_NAME} and {LEGACY_MANIFEST_NAME} do not match")
        return manifest
    return json.loads(legacy.read_text(encoding="utf-8"))


def package(extension, output):
    manifest = read_manifest(extension)
    ext_id, version = manifest["id"], manifest["version"]
    name = f"{ext_id}-{version}.tar.gz"
    manifest_src = extension / MANIFEST_NAME
    if not manifest_src.is_file():
        manifest_src = extension / LEGACY_MANIFEST_NAME
    with tempfile.TemporaryDirectory(prefix="duomu-package-", dir=output) as temporary:
        directory = Path(temporary)
        notices = directory / "THIRD_PARTY_NOTICES"
        write_notices(extension, notices)
        files = {filename: extension / filename for filename in METADATA if filename != MANIFEST_NAME}
        files[MANIFEST_NAME] = manifest_src
        files[LEGACY_MANIFEST_NAME] = manifest_src
        files.update(build_programs(extension, directory, manifest["runtime"]["command"]))
        files.update({"LICENSE": ROOT / "LICENSE", notices.name: notices})
        artifact = directory / name
        archive(artifact, files)
        checksum = hashlib.sha256()
        with artifact.open("rb") as contents:
            for chunk in iter(lambda: contents.read(1 << 20), b""):
                checksum.update(chunk)
        digest = checksum.hexdigest()
        entry = {
            "id": ext_id,
            "version": version,
            "name": manifest["name"],
            "description": manifest["description"],
            "package": {
                "url": f"release:{ext_id}-v{version}/{name}",
                "sha256": digest,
                "size": artifact.stat().st_size,
            },
        }
        hashes = directory / f"{name}.sha256"
        hashes.write_text(f"{digest}  {name}\n", encoding="ascii")
        for file in (artifact, hashes):
            file.replace(output / file.name)
    print(output / name)
    return entry


def package_market(output, selected):
    index = json.loads((ROOT / INDEX_NAME).read_text(encoding="utf-8"))
    entries = {entry["id"]: entry for entry in index["extensions"]}
    output.mkdir(parents=True, exist_ok=True)
    for name in selected:
        entry = package(EXTENSIONS / name, output)
        entries[entry["id"]] = entry
    index["extensions"] = sorted(entries.values(), key=lambda entry: entry["id"])
    payload = json.dumps(index, indent=2, ensure_ascii=False) + "\n"
    (output / INDEX_NAME).write_text(payload, encoding="utf-8")
    (output / LEGACY_INDEX_NAME).write_text(payload, encoding="utf-8")


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("-o", "--output", type=Path, default=ROOT / "dist")
    available = sorted(path.parent.name for path in EXTENSIONS.glob(f"*/{MANIFEST_NAME}"))
    cli.add_argument("-e", "--extension", action="append", choices=available,
                     help="package only this extension (repeatable, defaults to all)")
    args = cli.parse_args()
    package_market(args.output.resolve(), args.extension or available)


if __name__ == "__main__":
    main()
