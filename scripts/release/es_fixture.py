"""Reproduce the two offline schema slices from a pinned Juniper/yang clone."""

import argparse
import hashlib
import json
from pathlib import Path
import subprocess
import tempfile

from family_inputs import YANG_COMMIT


ROOT = Path(__file__).resolve().parents[2]
RELEASES = ("25.2R1", "25.4R1")
TARGETS = {
    "configuration/vlans/vlan/name",
    "configuration/vlans/vlan/no-local-switching",
    "configuration/vlans/vlan/activate-on-local-ports",
    "configuration/vlans/vlan/forwarding-options/dhcp-relay/arp-inspection",
}
FIELDS = ("name", "type", "leaf-type", "base-type", "key", "ordered-by", "presence", "status")


def slice_node(node, path):
    if not any(target == path or target.startswith(path + "/") for target in TARGETS):
        return None
    result = {k: node[k] for k in FIELDS if k in node}
    children = []
    for child in node.get("children", []):
        item = slice_node(child, f"{path}/{child['name']}")
        if item is not None:
            children.append(item)
    if children:
        result["children"] = children
    return result


def extract(clone, release, work):
    prefix = f"{release.split('R')[0]}/{release}/native/conf-and-rpcs"
    conf = f"{prefix}/junos-es/conf/models"
    modules = [
        f"{prefix}/common/models/junos-common-types@2025-01-01.yang",
        f"{conf}/junos-es-conf-root@2025-01-01.yang",
        f"{conf}/junos-es-conf-vlans@2025-01-01.yang",
    ]
    hashes = {}
    for module in modules:
        raw = subprocess.check_output(["git", "-C", clone, "show", f"{YANG_COMMIT}:{module}"])
        hashes[module] = hashlib.sha256(raw).hexdigest()
        (work / Path(module).name).write_bytes(raw)
    data = json.loads(subprocess.check_output([
        "pyang", "--plugindir", str(ROOT / "jtaf_pyang_plugin"), "-f", "jtaf",
        "-p", str(work), *(str(work / Path(m).name) for m in modules[1:]),
    ]))
    config, = [c for c in data["root"]["children"] if c["name"] == "configuration"]
    return {
        "source": {"commit": YANG_COMMIT, "release": release, "sha256": hashes},
        "root": {"name": "root", "type": "container", "children": [slice_node(config, "configuration")]},
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("yang_clone", type=Path)
    parser.add_argument("output", type=Path)
    args = parser.parse_args()
    args.output.mkdir(parents=True, exist_ok=True)
    for release in RELEASES:
        with tempfile.TemporaryDirectory() as work:
            data = extract(args.yang_clone, release, Path(work))
        (args.output / f"es-{release}.json").write_text(json.dumps(data, indent=2) + "\n")


if __name__ == "__main__":
    main()
