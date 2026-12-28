#!/usr/bin/env python3
"""Unit tests for Synology DSM 7 Package Source catalog builder."""

from __future__ import annotations

import hashlib
import importlib.util
import io
import json
from pathlib import Path
import tarfile
import tempfile
import unittest

_SPEC = importlib.util.spec_from_file_location(
    "build_catalog", Path(__file__).resolve().parent / "build-catalog.py"
)
assert _SPEC is not None and _SPEC.loader is not None
bc = importlib.util.module_from_spec(_SPEC)
_SPEC.loader.exec_module(bc)


class BuildCatalogTests(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory(prefix="synosql-catalog-test-")
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.dist = self.root / "dist"
        self.dist.mkdir()
        self.output = self.root / "site"
        self.icon_72 = self.root / "icon72.png"
        self.icon_256 = self.root / "icon256.png"
        self.icon_72.write_bytes(b"PNG72")
        self.icon_256.write_bytes(b"PNG256")
        self.write_spk("x86_64", "1.5.0-0001", "x86_64 apollolake geminilake")
        self.write_spk("aarch64", "1.5.0-0001", "aarch64 armv8 armada37xx rtd1619b")

    def write_spk(self, arch_key: str, version: str, arch_tokens: str, pkg: str = "synosqlbackup") -> Path:
        info = (
            f'package="{pkg}"\n'
            f'version="{version}"\n'
            'displayname="Active SQL Backup"\n'
            'description="Agentless SQL Server Backup"\n'
            'description_ara="نسخ احتياطي لقواعد بيانات SQL"\n'
            f'arch="{arch_tokens}"\n'
            'maintainer="Active SQL Backup"\n'
            'maintainer_url="https://github.com/MohammedXAbdo/synology-sql-backup"\n'
            'distributor="Active SQL Backup"\n'
            'distributor_url="https://github.com/MohammedXAbdo/synology-sql-backup"\n'
            'support_url="https://github.com/MohammedXAbdo/synology-sql-backup/issues"\n'
        ).encode("utf-8")
        path = self.dist / f"SynoSQLBackup_{arch_key}_1.5.0-0001.spk"
        with tarfile.open(path, "w") as tar:
            ti = tarfile.TarInfo("INFO")
            ti.size = len(info)
            tar.addfile(ti, io.BytesIO(info))
        return path

    def run_build(self, **overrides):
        kwargs = {
            "version": "1.5.0-0001",
            "tag": "v1.5.0",
            "repo": "MohammedXAbdo/synology-sql-backup",
            "base_url": "https://mohammedxabdo.github.io/synology-sql-backup/",
            "dist_dir": self.dist,
            "output_dir": self.output,
            "changelog": "Package Source + Auto-check",
            "icon_72": self.icon_72,
            "icon_256": self.icon_256,
        }
        kwargs.update(overrides)
        return bc.build_catalog(**kwargs)

    def test_generates_valid_catalogs_hashes_and_landing_page(self) -> None:
        self.run_build()
        for arch_key in ("x86_64", "aarch64"):
            data = (self.dist / f"SynoSQLBackup_{arch_key}_1.5.0-0001.spk").read_bytes()
            idx_path = self.output / arch_key / "index.json"
            self.assertTrue(idx_path.is_file())
            payload = json.loads(idx_path.read_text(encoding="utf-8"))
            self.assertIn("packages", payload)
            entry = payload["packages"][0]
            self.assertEqual(entry["package"], "synosqlbackup")
            self.assertEqual(entry["version"], "1.5.0-0001")
            self.assertEqual(entry["size"], len(data))
            self.assertEqual(entry["md5"], hashlib.md5(data).hexdigest())
            self.assertEqual(entry["sha256"], hashlib.sha256(data).hexdigest())
            self.assertEqual(
                entry["link"],
                f"https://github.com/MohammedXAbdo/synology-sql-backup/releases/download/v1.5.0/SynoSQLBackup_{arch_key}_1.5.0-0001.spk",
            )
            self.assertEqual(
                entry["thumbnail"],
                [
                    "https://mohammedxabdo.github.io/synology-sql-backup/icon-72.png",
                    "https://mohammedxabdo.github.io/synology-sql-backup/icon-256.png",
                ],
            )
            self.assertFalse(entry["qinst"])
            self.assertTrue(entry["qupgrade"])
            self.assertFalse(entry["qstart"])
            self.assertEqual(entry["startable"], "yes")
            self.assertTrue(entry["desc"].startswith("Agentless SQL Server Backup"))

        self.assertTrue((self.output / ".nojekyll").is_file())
        self.assertEqual((self.output / "icon-72.png").read_bytes(), b"PNG72")
        self.assertEqual((self.output / "icon-256.png").read_bytes(), b"PNG256")
        html = (self.output / "index.html").read_text(encoding="utf-8")
        self.assertIn('<html lang="en" dir="ltr">', html)
        self.assertIn('dir="rtl" lang="ar"', html)
        self.assertIn("https://mohammedxabdo.github.io/synology-sql-backup/x86_64/index.json", html)
        self.assertIn("https://mohammedxabdo.github.io/synology-sql-backup/aarch64/index.json", html)
        self.assertIn("v1.5.0-0001", html)

    def test_rejects_mismatched_version_or_arch_before_writing(self) -> None:
        self.write_spk("aarch64", "1.4.0-0001", "aarch64 armada37xx")
        with self.assertRaisesRegex(ValueError, "version"):
            self.run_build()
        self.assertFalse(self.output.exists())

        self.write_spk("aarch64", "1.5.0-0001", "x86_64 apollolake")
        with self.assertRaisesRegex(ValueError, "armada37xx"):
            self.run_build()
        self.assertFalse(self.output.exists())

        self.write_spk("aarch64", "1.5.0-0001", "aarch64 armada37xx", pkg="other")
        with self.assertRaisesRegex(ValueError, "package"):
            self.run_build()
        self.assertFalse(self.output.exists())


if __name__ == "__main__":
    unittest.main()
