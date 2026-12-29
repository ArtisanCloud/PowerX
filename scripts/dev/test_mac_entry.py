"""Exercise the Mac transport without a network, a real checkout or any service."""

from pathlib import Path
import subprocess
import tempfile
import unittest


ENTRY = Path(__file__).with_name("mac-entry") / "remote.sh"


class MacEntryTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name).resolve()
        self.core = self.home / "core"
        self.core.mkdir()
        self.task = self.home / "trees" / "agent-1"
        self.task.mkdir(parents=True)
        self.tools = self.home / ".local/bin"
        self.tools.mkdir(parents=True)
        self.env = dict(HOME=str(self.home), PATH=f"{self.tools}:/usr/bin:/bin")
        self.stub("hostname", 'echo "${NODE-home-pc-ubuntu}"')
        self.stub("powerx-build", 'printf "%s\\n" "$PWD" "$@"')
        self.config = self.home / ".config/powerx/remotes"
        self.config.parent.mkdir(parents=True)
        self.config.write_text(f"home home-pc-ubuntu home-pc-ubuntu {self.core} {self.home}/trees\n"
                               f"office desk-ssh desk-02 {self.core} {self.home}/trees\n")
        self.config.chmod(0o600)
        # Have a login shell parse the exact quoted string received by SSH.
        self.stub("ssh", r"""
while [ "$#" -gt 2 ]; do
    case $1 in
        -o) [ "$2" != StrictHostKeyChecking=yes ] || strict=yes; shift 2 ;;
        -T|-n) shift ;;
        *) exit 90 ;;
    esac
done
[ "$strict" = yes ] && [ "$1" = "${ALIAS-home-pc-ubuntu}" ] || exit 91
exec /bin/sh -c "$2"
""")
        self.stub("git", r"""
case "$*" in
    "rev-parse --show-toplevel") pwd ;;
    "rev-parse --absolute-git-dir") echo "$HOME/core/.git" ;;
    "rev-parse --path-format=absolute --git-common-dir") echo "${COMMON-$HOME/core/.git}" ;;
    "rev-parse HEAD") echo revision ;;
    "remote get-url origin") echo "${ORIGIN-https://github.com/ArtisanCloud/PowerX.git}" ;;
    "branch --show-current")
        if [ "$PWD" = "$HOME/core" ]; then echo "${MAIN-develop}"; else echo "${BRANCH-agent-1}"; fi ;;
    "--no-optional-locks status --short --branch") echo status ;;
    "worktree list --porcelain") echo "worktree $HOME/trees/agent-1" ;;
    *) exit 92 ;;
esac
""")

    def stub(self, name, body):
        tool = self.tools / name
        tool.write_text("#!/bin/sh\n" + body + "\n")
        tool.chmod(0o700)

    def run_entry(self, *args, code=0, stdin="", entry=ENTRY, **env):
        result = subprocess.run([entry, *args], cwd=self.home, text=True, input=stdin,
                                capture_output=True, timeout=10, env={**self.env, **env})
        self.assertEqual(result.returncode, code, result.stderr)
        return result.stdout

    def test_default_and_task(self):
        self.assertIn(f"@home-pc-ubuntu {self.core}\nrevision\nstatus", self.run_entry())
        self.assertEqual(self.run_entry("--tree", "agent-1", "cmd", "pwd"), f"{self.task}\n")
        self.assertEqual(self.run_entry("shell", stdin="pwd\n"), f"{self.core}\n")

    def test_boundaries(self):
        for tree in ("", "..", "../etc", "a/b", "two words", "-unsafe", "a\nb"):
            self.run_entry("--tree", tree, "status", code=2)
        for args in [("cmd",), ("status", "unexpected"), ("--tree",), ("unknown",)]:
            self.run_entry(*args, code=2)
        self.run_entry("--tree", "missing", "cmd", "pwd", code=78)
        for key, value in (("NODE", "other"), ("ORIGIN", "other"), ("MAIN", "feature"),
                           ("BRANCH", ""), ("BRANCH", "develop"), ("COMMON", "/other/.git")):
            self.run_entry("--tree", "agent-1", "cmd", "pwd", code=78, **{key: value})

    def test_workstation_routes_and_rejects_mismatched_bindings(self):
        env = dict(NODE="desk-02", ALIAS="desk-ssh")
        self.assertIn("@desk-02", self.run_entry("--target", "office", "status", **env))
        args = ("build", "dev", "--target", "office", "status")
        self.assertEqual(self.run_entry(*args, **env), f"{self.core}\ndev\n--target\noffice\nstatus\n")
        self.assertEqual(self.run_entry("--target", "office", "build", "test", **env),
                         f"{self.core}\n--target\noffice\ntest\n")
        self.run_entry("--target", "home", *args, code=2)
        self.run_entry(*args, ALIAS="desk-ssh", code=78)
        self.run_entry("--target", "missing", "status", code=78)
        self.run_entry("--target", "../bad", "status", code=2)
        self.config.chmod(0o666)
        self.run_entry("status", code=78)
        self.config.chmod(0o600)
        self.config.write_text(self.config.read_text() * 2)
        self.run_entry("status", code=78)
        self.config.unlink()
        self.run_entry("status", code=78)

    def test_literal_arguments_stdin_and_exit(self):
        args = ["", "a b", "x'y", '"$HOME"', "$(pwd); *", "中文\nz", "back\\slash"]
        self.assertEqual(self.run_entry("cmd", "printf", "%s\\n", *args), "\n".join(args) + "\n")
        self.assertEqual(self.run_entry("cmd", "cat", stdin="a\nb\n"), "a\nb\n")
        self.run_entry("cmd", "sh", "-c", "exit 39", code=39)
        self.stub("ssh", "exit 255")
        self.run_entry("build", "test", code=255)

    def test_build_routes(self):
        self.assertEqual(self.run_entry("build", "dev", "status"), f"{self.core}\ndev\n--target\nhome\nstatus\n")
        for name in ("powerx-build", "powerx-home"):
            alias = self.home / name
            alias.symlink_to(ENTRY)
            result = self.run_entry("--tree", "agent-1", "--list", "test", entry=alias)
            self.assertEqual(result, f"{self.task}\n--target\nhome\n--list\ntest\n")


if __name__ == "__main__":
    unittest.main()
