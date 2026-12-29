"""Check the Core launcher without contacting a node or running a build."""

from pathlib import Path
import subprocess
import tempfile
import unittest


LAUNCHER = Path(__file__).resolve().parents[1] / "powerx-build"


class PowerXBuildTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory(prefix="powerx-build-")
        self.addCleanup(temp.cleanup)
        home = Path(temp.name)
        tools = home / ".local/bin"
        tools.mkdir(parents=True)
        self.core = home / "Core project"
        self.backend = self.core / "backend"
        self.backend.mkdir(parents=True)
        (self.backend / "go.mod").write_text("module github.com/ArtisanCloud/PowerX\n")
        self.env = {
            "HOME": str(home),
            "PATH": f"{tools}:/usr/bin:/bin",
            "CORE": str(self.core),
        }
        # A node snapshot has no .git directory. Stand in for root discovery only.
        git = tools / "git"
        git.write_text('#!/bin/sh\n[ "$*" = "rev-parse --show-toplevel" ] || exit 64\necho "$CORE"\n')
        git.chmod(0o755)
        self.runner = tools / "xdocker-build"
        self.runner.write_text(
            '#!/bin/sh\n'
            'printf "%s\\0" "$@" >> "$HOME/calls"\n'
            'exit "${RUNNER_STATUS:-0}"\n'
        )
        self.runner.chmod(0o755)
        self.calls = home / "calls"

    def invoke(self, *args, status=0):
        self.calls.unlink(missing_ok=True)
        result = subprocess.run(
            [LAUNCHER, *args], cwd=self.backend, env=self.env,
            text=True, capture_output=True, timeout=10,
        )
        self.assertEqual(result.returncode, status, result.stderr)
        if not self.calls.exists():
            return []
        return self.calls.read_bytes().decode().split("\0")[:-1]

    def test_routing_and_preview(self):
        for task, kind, scope in (
            ("test", "test", "backend"),
            ("pg-test", "build", "backend"),
            ("web-test", "build", "web-admin"),
            ("build", "build", "backend"),
            ("web-build", "build", "web-admin"),
            ("dev-build", "build", "backend"),
            ("dev-web-build", "build", "web-admin"),
            ("package", "pack", "backend"),
            ("web-package", "pack", "web-admin"),
        ):
            with self.subTest(task=task):
                extra = ["HEAD", "v1.2"] if kind == "pack" else []
                args = self.invoke("--list", task, *extra)
                layout = "short" if task.startswith("dev-") else "standard"
                options = [
                    "run", "--project", "PowerX", "--kind", kind,
                    "--source", "powerx-build", "--dir", scope, "--wait", "1800",
                    "--artifact-layout", layout,
                ]
                if kind == "pack":
                    options += ["--ref", "HEAD"]
                    self.assertEqual(args[-1], "v1.2")
                self.assertEqual(args[:args.index("--")], options + ["--list"])
                self.assertEqual(args.count("run"), 1)

    def test_shorthand_and_explicit_task_match(self):
        args = self.invoke("build", "HEAD")
        self.assertEqual(args, self.invoke("run", "--task", "build", "--ref", "HEAD"))
        self.assertNotIn("--list", args)

    def test_heavy_test_and_literal_arguments(self):
        pattern = "Test with spaces|TestOther$"
        args = self.invoke("test", "--source", "ide", "--wait", "0", "--",
                           "-run", pattern, "./...")
        self.assertEqual(args[args.index("--kind") + 1], "build")
        self.assertEqual(args[args.index("--source") + 1], "ide")
        self.assertEqual(args[args.index("--wait") + 1], "0")
        self.assertEqual(args[-3:], ["-run", pattern, "./..."])

    def test_queue_errors_are_returned_without_retry(self):
        for code in (124, 125):
            with self.subTest(code=code):
                self.env["RUNNER_STATUS"] = str(code)
                args = self.invoke("test", status=code)
                self.assertEqual(args.count("run"), 1)
                self.assertEqual(args[-1], "./internal/infra/storage_budget")

    def test_node_selection(self):
        for task in ("dev-build", "dev-web-build", "test", "build", "doctor", "jobs"):
            args = self.invoke("--target", "desk-2", task)
            self.assertEqual(args.count("--node"), 1)
            self.assertEqual(args[args.index("--node") + 1], "desk-2")
        for bad in [("--target", "../other", "test"), ("--target", "a", "--target", "b", "build"),
                    ("--target", "a", "doctor", "--node=b"), ("--target", "a", "dev", "--target", "b", "status")]:
            self.assertEqual(self.invoke(*bad, status=2), [])

    def test_queries(self):
        self.assertEqual(self.invoke("doctor", "--json"), ["doctor", "--json"])
        self.assertEqual(self.invoke("jobs", "--limit", "3"),
                         ["jobs", "--project", "PowerX", "--limit", "3"])

    def test_invalid_input_never_submits(self):
        for args in (("package", "HEAD"), ("web-package", "HEAD", "../bad"),
                     ("build", "HEAD", "--ref", "other"), ("dev-build", "--ref", "HEAD"),
                     ("test", "--wait", "-1"), ("unknown",)):
            with self.subTest(args=args):
                self.assertEqual(self.invoke(*args, status=2), [])
        (self.backend / "go.mod").write_text("module unrelated\n")
        self.assertEqual(self.invoke("build", status=2), [])

    def test_mac_checkout_never_submits_a_snapshot(self):
        uname = self.runner.with_name("uname")
        uname.write_text("#!/bin/sh\necho Darwin\n")
        uname.chmod(0o755)
        self.assertEqual(self.invoke("test", status=78), [])
        self.assertEqual(self.invoke("dev", "update", "backend", status=78), [])

    def test_missing_client(self):
        self.runner.unlink()
        self.assertEqual(self.invoke("test", status=2), [])


if __name__ == "__main__":
    unittest.main()
