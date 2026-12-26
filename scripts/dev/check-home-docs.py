"""Read-only comparison of Core's Home guide, project entry points and templates."""

import argparse
from hashlib import sha256
from pathlib import Path
import re
import sys


CORE = Path(__file__).resolve().parents[2]
GUIDE = "docs/ops/powerx-home.md"
BEGIN = "<!-- powerx-home:begin -->"
END = "<!-- powerx-home:end -->"
TEMPLATES = ("scaffold/templates", "tools/cli/internal/templates/data")


def read(root, name):
    path = root / name
    if path.resolve() != root.resolve() / name or not path.is_file():
        raise ValueError(f"{path}: missing or not a local file")
    return path.read_bytes()


def rule(text):
    if text.count(BEGIN) != 1 or text.count(END) != 1 or text.index(BEGIN) >= text.index(END):
        raise ValueError("AGENTS.md: expected exactly one powerx-home block")
    return text[text.index(BEGIN):text.index(END) + len(END)]


def inspect(root, guide, expected, suffix=""):
    # The PadelU documentation workspace keeps its existing capitalized Docs tree.
    name = GUIDE
    if not suffix and not (root / GUIDE).exists() and (root / "Docs/operations/powerx-home.md").exists():
        name = "Docs/operations/powerx-home.md"
    if read(root, name + suffix) != guide:
        raise ValueError(f"{name}{suffix}: guide differs from Core")
    agents = read(root, "AGENTS.md" + suffix).decode()
    if rule(agents) != expected.replace(GUIDE, name):
        raise ValueError(f"AGENTS.md{suffix}: different PowerX Home instructions")
    alias = read(root, "AGENT.md" + suffix).decode()
    if f"]({name})" not in alias:
        raise ValueError(f"AGENT.md{suffix}: missing link to {name}")
    return agents, alias


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--framework", type=Path, help="also check both template trees")
    parser.add_argument("projects", metavar="PROJECT", type=Path, nargs="*",
                        help="existing or newly generated project roots")
    args = parser.parse_args()
    try:
        guide = read(CORE, GUIDE)
        expected = rule(read(CORE, "AGENTS.md").decode())
        version = re.search(r"\*\*协作规范 (v[0-9.]+) ", guide.decode())
        if not version or f" {version[1]}]({GUIDE})" not in expected:
            raise ValueError("Core guide version and AGENTS.md link disagree")
    except (OSError, ValueError, RuntimeError) as err:
        sys.exit(f"FAIL {CORE}: {err}")

    roots = [(CORE, ""), *((p, "") for p in args.projects)]
    if args.framework:
        roots.append((args.framework, ""))
        roots.extend((args.framework / t, ".tmpl") for t in TEMPLATES)
    errors = 0
    templates = None
    print(f"{version[1]} sha256={sha256(guide).hexdigest()}")
    for root, suffix in roots:
        try:
            agents = inspect(root, guide, expected, suffix)
            if suffix:
                if templates is not None and agents != templates:
                    raise ValueError("scaffold and embedded Agent templates differ")
                templates = agents
            print(f"OK {root}")
        except (OSError, ValueError, RuntimeError) as err:
            print(f"FAIL {root}: {err}", file=sys.stderr)
            errors += 1
    print(f"{len(roots)} checked, {errors} failed")
    return int(errors > 0)


if __name__ == "__main__":
    sys.exit(main())
