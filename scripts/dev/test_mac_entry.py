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
        # Substitute only the two fixed directories in the remote program.
        # Have a login shell parse the exact quoted string received by SSH.
        self.stub("ssh", r"""
while [ "$#" -gt 2 ]; do
    case $1 in
        -o) [ "$2" != StrictHostKeyChecking=yes ] || strict=yes; shift 2 ;;
        -T|-n) shift ;;
        *) exit 90 ;;
    esac
done
[ "$strict" = yes ] && [ "$1" = home-pc-ubuntu ] || exit 91
script=$(printf '%s' "$2" | sed "s|^main=/data/workspace/X/PowerX/Core/PowerX$|main=$HOME/core|;s|^    dir=/data/worktrees/PowerX/|    dir=$HOME/trees/|")
exec /bin/sh -c "$script"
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

    def test_literal_arguments_stdin_and_exit(self):
        args = ["", "a b", "x'y", '"$HOME"', "$(pwd); *", "中文\nz", "back\\slash"]
        self.assertEqual(self.run_entry("cmd", "printf", "%s\\n", *args), "\n".join(args) + "\n")
        self.assertEqual(self.run_entry("cmd", "cat", stdin="a\nb\n"), "a\nb\n")
        self.run_entry("cmd", "sh", "-c", "exit 39", code=39)
        self.stub("ssh", "exit 255")
        self.run_entry("build", "test", code=255)

    def test_build_routes(self):
        self.assertEqual(self.run_entry("build", "dev", "status"), f"{self.core}\ndev\nstatus\n")
        for name in ("powerx-build", "powerx-home"):
            alias = self.home / name
            alias.symlink_to(ENTRY)
            result = self.run_entry("--tree", "agent-1", "--list", "test", entry=alias)
            self.assertEqual(result, f"{self.task}\n--list\ntest\n")


if __name__ == "__main__":
    unittest.main()
