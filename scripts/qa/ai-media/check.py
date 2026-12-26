"""Check Media v2 with the consumer's pinned Framework. No writes to plugin sources."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import tempfile


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mediax_studio", type=Path, help="MediaXStudio checkout")
    checkout = parser.parse_args().mediax_studio.resolve()
    here = Path(__file__).resolve().parent
    plugin = checkout / "backend"
    package = Path("internal/services/creation/director")
    if not (plugin / package / "service_test.go").is_file():
        parser.error("path must contain the MediaXStudio director tests")
    virtual = plugin / package / "powerx_bound_catalog_test.go"
    if virtual.exists():
        parser.error(f"refusing to shadow {virtual}")
    with tempfile.TemporaryDirectory(prefix="powerx-ai-media-") as output:
        env = dict(os.environ, GOWORK="off", POWERX_AI_MEDIA_TEST_DSN="",
                   POWERX_TEST_MEDIA_CATALOG_DIR=output)
        test = ["go", "test", "-count=1", "-mod=readonly", "-v"]
        subprocess.run(test + ["-run", "^TestMediaBindingCatalogContract$",
                               "./internal/service/ai"],
                       cwd=here.parents[2] / "backend", env=env, check=True)
        overlay = Path(output) / "overlay.json"
        overlay.write_text(json.dumps({"Replace": {
            str(virtual): str(here / "testdata/mediax_catalog_test.go")
        }}), encoding="utf-8")
        subprocess.run(test + ["-overlay", str(overlay), "-run",
                               "^TestPowerXBoundImageCatalog$", "./" + str(package)],
                       cwd=plugin, env=env, check=True)


if __name__ == "__main__":
    main()
