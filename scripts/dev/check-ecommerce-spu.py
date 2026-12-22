"""Inspect a PowerXECommerce 0.4.15 or 0.4.16 compact dist on Home without extracting or running it."""

import argparse
import gzip
from hashlib import sha256
from pathlib import Path
import re
import sys
import tarfile
import zlib

import yaml


PLUGIN = "com.powerx.plugins.ecommerce"
BINARY = "backend/bin/plugin"
MIGRATE = "backend/bin/migrate"
ADMIN = "web-admin/.output/server/index.mjs"
FIXTURE = Path(__file__).resolve().parents[2] / "backend/internal/service/agent_routing/spustatus/testdata/0.4.15"
# These full indexes were tested with the approved operation definitions. The
# smaller, synthetic catalog in the unit test is intentionally different.
CATALOGS = {
    "plugin.d/capabilities.yaml": "ca731d74dbf9f5f85efaa3a2a1e2fcdceb82321589955ac22915c7dad1813344",
    "plugin.d/rbac.yaml": "e7b62a730f575c7ed91a9761eb30b9bc98817ac8406fc4ee0876a1a60f74bc17",
}


LIST_CATALOGS = {
    "plugin.d/capabilities.yaml": "3099a781cf61a73d219f749dacec04868613af8982022a55b1c06471c98b45c4",
    "plugin.d/agent_tools.yaml": "f7ff42709424ef7db237702085349b0f8b5f283b0d795e06e2524a0322e57c19",
    "plugin.d/exposure.yaml": "675fa03e1623035ad5673530a07393878ba08c5fc90e16d2c24693113b9ad7d9",
    "plugin.d/rbac.yaml": "6dc51924bd2f6898f434cd79162cc9ca6a8ecd3dc9a22d2431357747dec4bc5e",
    "plugin.d/events.yaml": "55f61b68c5a6351ad292ca676044f4135e9c1e67665b2266eb276522437fd24f"
}


class InvalidPackage(ValueError):
    """Only fixed diagnostics may be shown outside the parser."""


def references(version="0.4.15"):
    if version not in ("0.4.15", "0.4.16"):
        raise InvalidPackage("该版本尚未通过 Core 审查")
    groups = ("status", "list") if version == "0.4.16" else ("status",)
    fixture = FIXTURE.parent / version
    expected = (LIST_CATALOGS if version == "0.4.16" else CATALOGS).copy()
    for group in groups:
        for operation in ("prepare", "inspect", "read"):
            name = f"{PLUGIN}.product.spu.{group}.{operation}"
            for stem, ext in (("capabilities", "yaml"), ("schema/input", "json"), ("schema/output", "json")):
                path = f"contracts/{stem}/{name}.{ext}"
                expected[path] = sha256((fixture / path).read_bytes()).hexdigest()
        for file in ("SKILL.md", "schema.input.json", "schema.output.json",
                     "locales/zh-CN/skill-sync.json", "locales/zh-CN/business-routing.v1.json"):
            path = f"skills/spu-{group}-query/{file}"
            expected[path] = sha256((fixture / path).read_bytes()).hexdigest()
    # Both packages carry the same draft for the original managed agent.
    draft = "skills/spu-status-query/locales/zh-CN/agent-draft.json"
    expected[draft] = sha256((FIXTURE / draft).read_bytes()).hexdigest()
    return expected


class ManifestLoader(yaml.SafeLoader):
    # Reject ambiguous manifests. Do not print any of their values or parse errors.
    def construct_mapping(self, node, deep=False):
        result = super().construct_mapping(node, deep)
        if len(result) != len(node.value):
            raise InvalidPackage("plugin.yaml 存在重复字段")
        return result


def inspect_manifest(raw, problems, version):
    try:
        doc = yaml.load(raw, Loader=ManifestLoader)
    except (yaml.YAMLError, RecursionError, TypeError, ValueError):
        problems.append("plugin.yaml 解析失败或存在重复字段")
        return
    fields = {
        "id": PLUGIN, "version": version, "runtime.kind": "process",
        "runtime.entry": BINARY, "runtime.pin_executable": True,
        "endpoints.http_base_path": "/api/v1", "migrations.entry": MIGRATE,
        "frontend.admin.kind": "process", "frontend.admin.process.entry": "node",
        "frontend.admin.process.args": ["./" + ADMIN],
    }
    for key in ("capabilities", "rbac", "exposure", "agent_tools", "events"):
        fields["catalogs." + key] = "./plugin.d/" + key + ".yaml"
    for key, want in fields.items():
        value = doc
        for step in key.split("."):
            value = value.get(step) if isinstance(value, dict) else None
        if key.startswith("catalogs.") and isinstance(value, str):
            value = "./" + value.removeprefix("./")
        if type(value) is not type(want) or value != want:
            problems.append("plugin.yaml 需核对 " + key)


def read_member(stream, item, path, problems, version):
    digest = sha256()
    with stream.extractfile(item) as src:
        if path == "plugin.yaml":
            if item.size > 1 << 20:
                raise InvalidPackage("plugin.yaml 超过 1 MiB")
            inspect_manifest(src.read(), problems, version)
        if path in (BINARY, MIGRATE):
            head = src.read(64)
            if (not item.mode & 0o111 or len(head) != 64 or head[:7] != b"\x7fELF\x02\x01\x01"
                    or head[16:18] not in (b"\x02\x00", b"\x03\x00") or head[18:20] != b"\x3e\x00"):
                problems.append(path + " 需为可执行的 Linux amd64 ELF 文件")
            digest.update(head)
        for chunk in iter(lambda: src.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def inspect_archive(source, archive_sha, plugin_sha, version="0.4.15"):
    expected = references(version)
    expected[BINARY] = plugin_sha
    required = {*expected, "plugin.yaml", ADMIN, MIGRATE, "plugin.d/events.yaml",
                "plugin.d/agent_tools.yaml", "plugin.d/exposure.yaml"}
    problems = []
    seen = set()
    total = 0
    if source.is_symlink() or not source.is_file() or source.stat().st_size > 2 << 30:
        raise InvalidPackage("请指定不超过 2 GiB 的普通 package.tar.gz 文件")
    with source.open("rb") as raw:
        digest = sha256()
        for chunk in iter(lambda: raw.read(1 << 20), b""):
            digest.update(chunk)
        if digest.hexdigest() != archive_sha:
            raise InvalidPackage("整包 SHA-256 与交付记录不一致")
        raw.seek(0)
        with gzip.GzipFile(fileobj=raw) as data, tarfile.open(fileobj=data, mode="r:") as bundle:
            for i, item in enumerate(bundle):
                path = item.name.removeprefix("./")
                parts = path.split("/")
                # Match the Core tar installer limits. Never follow a link.
                total += item.size
                if i > 100000 or item.size < 0 or total > 4 << 30:
                    raise InvalidPackage("超出安装包容量或文件数限制")
                if (parts[0] != "payload" or any(p in ("", ".", "..") for p in parts)
                        or "\\" in path or path in seen or not (item.isdir() or item.isreg())
                        or item.issparse() or (len(parts) == 1 and not item.isdir())):
                    raise InvalidPackage("安装包目录、路径或文件类型不符合要求")
                seen.add(path)
                name = path.removeprefix("payload/")
                if name not in required or not item.isreg() or item.size == 0:
                    continue
                required.remove(name)
                actual = read_member(bundle, item, name, problems, version)
                if name in expected and actual != expected[name]:
                    problems.append("摘要不一致 " + name)
            # Consume the gzip trailer as well so a broken CRC cannot pass.
            trailer = data.read((1 << 20) + 1)
            if len(trailer) > 1 << 20 or trailer.strip(b"\0"):
                raise InvalidPackage("压缩包包含额外内容")
    return problems + ["缺少或为空 " + name for name in sorted(required)]


def digest_arg(value):
    value = value.removeprefix("sha256:")
    if not re.fullmatch("[a-f0-9]{64}", value):
        raise argparse.ArgumentTypeError("需提供 64 位小写 SHA-256")
    return value


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("archive", type=Path)
    parser.add_argument("--version", choices=("0.4.15", "0.4.16"), default="0.4.15")
    parser.add_argument("--archive-sha256", required=True, type=digest_arg)
    parser.add_argument("--plugin-sha256", required=True, type=digest_arg)
    args = parser.parse_args()
    try:
        problems = inspect_archive(args.archive, args.archive_sha256, args.plugin_sha256, args.version)
    except InvalidPackage as exc:
        problems = [str(exc)]
    except (OSError, EOFError, ValueError, zlib.error, tarfile.TarError):
        problems = ["无法读取安装包或 Core 联调基准文件"]
    if problems:
        for issue in problems:
            print(issue, file=sys.stderr)
        return 1
    print(f"{args.version} 文件和程序头预检通过。仍须核对来源、安装修订及实际运行进程。")
    print("implementation_sha256=sha256:" + args.plugin_sha256)
    return 0


if __name__ == "__main__":
    sys.exit(main())
