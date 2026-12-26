"""Offline smoke tests for the cross-repository documentation check."""

from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest


SCRIPT = Path(__file__).with_name("check-home-docs.py")
CORE = SCRIPT.resolve().parents[2]
DOC = "docs/ops/powerx-home.md"


class HomeDocsTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        for suffix, dest in (("", self.root), (".tmpl", self.root / "scaffold/templates"),
                             (".tmpl", self.root / "tools/cli/internal/templates/data")):
            for name in ("AGENT.md", "AGENTS.md", DOC):
                path = dest / (name + suffix)
                path.parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(CORE / name, path)

    def check(self, success):
        result = subprocess.run([sys.executable, str(SCRIPT), "--framework", str(self.root)],
                                text=True, capture_output=True)
        self.assertEqual(result.returncode, 0 if success else 1, result.stdout + result.stderr)
        if not success:
            self.assertIn("FAIL", result.stderr)

    def test_project_rules_and_real_files(self):
        with (self.root / "AGENTS.md").open("a") as f:
            f.write("\nLocal policy\n")
        self.check(True)
        (self.root / DOC).unlink()
        (self.root / DOC).symlink_to(CORE / DOC)
        self.check(False)

    def test_missing_and_stale_inputs(self):
        for name in ("AGENT.md", "AGENTS.md", DOC, "scaffold/templates/" + DOC + ".tmpl",
                     "tools/cli/internal/templates/data/AGENT.md.tmpl"):
            with self.subTest(name=name):
                path = self.root / name
                original = path.read_bytes()
                path.unlink()
                self.check(False)
                path.write_text("stale\n")
                self.check(False)
                self.assertEqual(path.read_text(), "stale\n")
                path.write_bytes(original)

    def test_malformed_rule_and_template_divergence(self):
        path = self.root / "AGENTS.md"
        original = path.read_text()
        path.write_text(original + original)
        self.check(False)
        path.write_text(original.replace("powerx-home:end", "broken"))
        self.check(False)
        path.write_text(original)
        with (self.root / "scaffold/templates/AGENTS.md.tmpl").open("a") as f:
            f.write("\nchanged\n")
        self.check(False)


if __name__ == "__main__":
    unittest.main()
