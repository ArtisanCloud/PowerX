"""Run on Home with synthetic files only. No binary or plugin is launched."""

from contextlib import redirect_stderr, redirect_stdout
import importlib.util
from hashlib import sha256
import io
from pathlib import Path
import tarfile
import tempfile
import unittest
from unittest.mock import patch

import yaml


spec = importlib.util.spec_from_file_location("spu_check", Path(__file__).with_name("check-ecommerce-spu.py"))
checker = importlib.util.module_from_spec(spec)
spec.loader.exec_module(checker)
HEADER = b"\x7fELF\x02\x01\x01" + bytes(9) + b"\x02\x00\x3e\x00" + bytes(44)
SHA = sha256(HEADER).hexdigest()


class PackageCheck(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.path = Path(temp.name) / "package.tar.gz"
        self.manifest = {
            "id": checker.PLUGIN, "version": "0.4.15", "endpoints": {"http_base_path": "/api/v1"},
            "runtime": {"kind": "process", "entry": checker.BINARY, "pin_executable": True},
            "frontend": {"admin": {"kind": "process", "process": {"entry": "node", "args": ["./" + checker.ADMIN]}}},
            "migrations": {"entry": checker.MIGRATE},
            "catalogs": {k: f"plugin.d/{k}.yaml" for k in ("capabilities", "rbac", "events", "agent_tools", "exposure")},
        }
        self.files = {p: (checker.FIXTURE / p).read_bytes() for p in checker.references() if p not in checker.CATALOGS}
        self.files.update({p: b"test" for p in self.manifest["catalogs"].values()})
        self.files.update({checker.BINARY: HEADER, checker.MIGRATE: HEADER, checker.ADMIN: b"test"})

    def verify(self, extra=None, sha=None, plugin=SHA, version="0.4.15"):
        self.files.setdefault("plugin.yaml", yaml.safe_dump(self.manifest).encode())
        with tarfile.open(self.path, "w:gz") as out:
            parent = tarfile.TarInfo("payload/")
            parent.type = tarfile.DIRTYPE
            out.addfile(parent)
            for name, body in self.files.items():
                item = tarfile.TarInfo("payload/" + name)
                item.mode, item.size = 0o755, len(body)
                out.addfile(item, io.BytesIO(body))
            if extra:
                out.addfile(extra)
        before = self.path.read_bytes()
        catalogs = checker.LIST_CATALOGS if version == "0.4.16" else checker.CATALOGS
        with patch.dict(catalogs, {key: sha256(b"test").hexdigest() for key in catalogs}):
            result = checker.inspect_archive(self.path, sha or sha256(before).hexdigest(), plugin, version)
        self.assertEqual(before, self.path.read_bytes())
        self.assertEqual([self.path], list(self.path.parent.iterdir()))
        return result

    def test_dist_layout(self):
        self.assertEqual([], self.verify())

    def test_list_and_status_profiles_are_pinned_together(self):
        version = "0.4.16"
        self.manifest["version"] = version
        fixture = checker.FIXTURE.parent / version
        for path in checker.references(version):
            if path not in checker.LIST_CATALOGS and not path.endswith("/agent-draft.json"):
                self.files[path] = (fixture / path).read_bytes()
        self.assertEqual([], self.verify(version=version))
        self.assertIn("plugin.yaml 需核对 version", self.verify())
        status = f"contracts/schema/input/{checker.PLUGIN}.product.spu.status.read.json"
        self.files[status] = (checker.FIXTURE / status).read_bytes()
        listing = "skills/spu-list-query/locales/zh-CN/business-routing.v1.json"
        del self.files[listing]
        self.assertCountEqual(["摘要不一致 " + status, "缺少或为空 " + listing], self.verify(version=version))
        with self.assertRaisesRegex(ValueError, "版本"):
            checker.references("0.4.17")

    def test_plugin_draft_without_pin(self):
        del self.manifest["runtime"]["pin_executable"]
        self.assertEqual(["plugin.yaml 需核对 runtime.pin_executable"], self.verify())

    def test_pin_must_be_boolean_and_unique(self):
        self.manifest["runtime"]["pin_executable"] = 1
        self.assertIn("plugin.yaml 需核对 runtime.pin_executable", self.verify())
        self.files["plugin.yaml"] += b"runtime: {}\n"
        self.assertIn("重复字段", self.verify()[0])

    def test_missing_and_changed_assets(self):
        del self.files[checker.ADMIN]
        del self.files["skills/spu-status-query/SKILL.md"]
        self.files["plugin.d/rbac.yaml"] = b"changed"
        self.files["skills/spu-status-query/schema.input.json"] = b"{}"
        issues = self.verify()
        self.assertEqual(4, len(issues))
        self.assertIn("摘要不一致 plugin.d/rbac.yaml", issues)
        self.assertIn("缺少或为空 " + checker.ADMIN, issues)

    def test_independent_hashes_and_platform(self):
        with self.assertRaisesRegex(ValueError, "整包"):
            self.verify(sha="0" * 64)
        self.assertIn("摘要不一致 " + checker.BINARY, self.verify(plugin="0" * 64))
        self.files[checker.MIGRATE] = b"wrong-platform"
        self.assertIn(checker.MIGRATE, self.verify()[0])

    def test_command_requires_both_digests(self):
        self.assertEqual([], self.verify())
        command = ["check-ecommerce-spu.py", str(self.path), "--archive-sha256",
                   sha256(self.path.read_bytes()).hexdigest(), "--plugin-sha256", "sha256:" + SHA]
        with patch.dict(checker.CATALOGS, {key: sha256(b"test").hexdigest() for key in checker.CATALOGS}):
            output, errors = io.StringIO(), io.StringIO()
            with patch("sys.argv", command), redirect_stdout(output), redirect_stderr(errors):
                self.assertEqual(0, checker.main())
                self.assertIn("implementation_sha256=sha256:" + SHA, output.getvalue())
                output.seek(0)
                output.truncate()
                command[-1] = "0" * 64
                self.assertEqual(1, checker.main())
                self.assertEqual("", output.getvalue())
                self.assertIn(checker.BINARY, errors.getvalue())

    def test_rejects_corrupted_gzip(self):
        self.assertEqual([], self.verify())
        broken = self.path.read_bytes()[:-4]
        self.path.write_bytes(broken)
        with self.assertRaises(EOFError):
            checker.inspect_archive(self.path, sha256(broken).hexdigest(), SHA)

    def test_archive_structure(self):
        link = tarfile.TarInfo("payload/linked")
        link.type, link.linkname = tarfile.SYMTYPE, "plugin.yaml"
        for item in (link, tarfile.TarInfo("payload/plugin.yaml"), tarfile.TarInfo("payload/../file")):
            with self.assertRaisesRegex(ValueError, "路径"):
                self.verify(extra=item)


if __name__ == "__main__":
    unittest.main()
