import json
from pathlib import Path
import tarfile
import tempfile
import unittest
from unittest.mock import patch

from package import (
    EXTENSIONS,
    INDEX_NAME,
    LEGACY_INDEX_NAME,
    LEGACY_MANIFEST_NAME,
    MANIFEST_NAME,
    ROOT,
    package,
    read_manifest,
)


def make_manifest(version="1.0.0"):
    return {
        "id": "demo",
        "version": version,
        "name": "Demo",
        "description": "Demo extension",
        "runtime": {"command": {"linux-amd64": "bin/demo-linux-amd64"}},
    }


def write_extension(ext_dir, duomu_manifest, legacy_manifest=None):
    ext_dir.mkdir(parents=True, exist_ok=True)
    (ext_dir / MANIFEST_NAME).write_text(json.dumps(duomu_manifest), encoding="utf-8")
    if legacy_manifest is not None:
        (ext_dir / LEGACY_MANIFEST_NAME).write_text(json.dumps(legacy_manifest), encoding="utf-8")
    for name in ("README.md", "icon.svg", "icon.LICENSE"):
        (ext_dir / name).write_text(name, encoding="utf-8")


def fake_build(extension, directory, commands):
    programs = {}
    for path in sorted(commands.values()):
        binary = directory / path
        binary.parent.mkdir(parents=True, exist_ok=True)
        binary.write_bytes(b"bin")
        programs[path] = binary
    return programs


def fake_notices(extension, destination):
    destination.write_text("notices\n", encoding="utf-8")


class PackageManifestParityTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.tmp = Path(temporary.name)
        self.output = self.tmp / "dist"
        self.output.mkdir()

    @patch("package.build_programs")
    @patch("package.write_notices")
    def test_rejects_mismatched_collie_and_duomu_manifests(self, write_notices, build_programs):
        cases = [
            ("only_collie_bumped", make_manifest("1.1.0"), make_manifest("1.0.0")),
            ("only_duomu_bumped", make_manifest("1.0.0"), make_manifest("1.1.0")),
        ]
        for label, collie_manifest, duomu_manifest in cases:
            with self.subTest(label=label):
                ext_dir = self.tmp / label
                write_extension(ext_dir, collie_manifest, duomu_manifest)
                with self.assertRaisesRegex(ValueError, "do not match"):
                    package(ext_dir, self.output)
                self.assertEqual(list(self.output.iterdir()), [])
        write_notices.assert_not_called()
        build_programs.assert_not_called()

    @patch("package.build_programs", side_effect=fake_build)
    @patch("package.write_notices", side_effect=fake_notices)
    def test_packs_identical_manifests_matching_entry_version(self, _write_notices, _build_programs):
        for label, legacy_manifest in (
            ("both_manifests", make_manifest("1.1.0")),
            ("single_manifest", None),
        ):
            with self.subTest(label=label):
                ext_dir = self.tmp / label
                out_dir = self.tmp / f"dist-{label}"
                out_dir.mkdir()
                manifest = make_manifest("1.1.0")
                write_extension(ext_dir, manifest, legacy_manifest)
                entry = package(ext_dir, out_dir)
                self.assertEqual((entry["id"], entry["version"]), ("demo", "1.1.0"))
                archive_path = out_dir / "demo-1.1.0.tar.gz"
                with tarfile.open(archive_path, "r:gz") as tar:
                    duomu_bytes = tar.extractfile(MANIFEST_NAME).read()
                    legacy_bytes = tar.extractfile(LEGACY_MANIFEST_NAME).read()
                self.assertEqual(duomu_bytes, legacy_bytes)
                self.assertEqual(json.loads(duomu_bytes.decode("utf-8")), manifest)

    def test_repo_manifests_and_market_indexes_match(self):
        extension_dirs = sorted(path.parent for path in EXTENSIONS.glob(f"*/{MANIFEST_NAME}"))
        self.assertTrue(extension_dirs)
        for ext_dir in extension_dirs:
            self.assertTrue((ext_dir / LEGACY_MANIFEST_NAME).is_file(), f"missing {LEGACY_MANIFEST_NAME} in {ext_dir}")
            read_manifest(ext_dir)
        duomu_index = json.loads((ROOT / INDEX_NAME).read_text(encoding="utf-8"))
        legacy_index = json.loads((ROOT / LEGACY_INDEX_NAME).read_text(encoding="utf-8"))
        self.assertEqual(duomu_index, legacy_index)
