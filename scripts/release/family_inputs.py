"""Inventory configuration model inputs, without checking out YANG blobs."""

import argparse
import csv
import re
import subprocess
import sys


YANG_COMMIT = "7a619c35c7d59d87fc224d96bd215aaa4e02ed25"
FAMILIES = ("mx", "es", "ex", "nfx", "qfx", "evo")
RELEASE = re.compile(r"(\d+\.\d+R\d+)(?:\.\d+)?(-EVO)?")
BASE = re.compile(r"(\d+)\.(\d+)R(\d+)")


def release_number(base):
    match = BASE.fullmatch(base)
    if not match:
        raise ValueError(f"invalid modeled base: {base}")
    return tuple(map(int, match.groups()))


def source_roots(files):
    roots = set()
    for path in files:
        train, _, rest = path.partition("/")
        if not re.fullmatch(r"\d+\.\d+", train):
            continue
        directory, _, _ = rest.partition("/")
        if directory.startswith(train + "R"):
            if not RELEASE.fullmatch(directory):
                raise ValueError(f"unrecognized release directory: {train}/{directory}")
            roots.add(f"{train}/{directory}")
        elif rest == "configuration.yang":
            roots.add(train)
    return roots


def inventory(paths):
    files = set(paths)
    parents = {p.rpartition("/")[0] for p in files if p.endswith(".yang")}
    for root in sorted(source_roots(files)):
        release = RELEASE.fullmatch(root.rsplit("/", 1)[-1])
        row = [root, release[1] if release else "unknown"]
        for family in FAMILIES:
            if (family == "evo") != root.endswith("-EVO"):
                row.append("-")
                continue
            dirname = "junos" if family == "mx" else f"junos-{family}"
            modern = "native/conf-and-rpcs"
            prefix = modern if family == "evo" else f"{modern}/{dirname}"
            candidates = [
                f"{prefix}/conf/models",
                f"{dirname}/conf",
            ]
            found = [p for p in candidates if f"{root}/{p}" in parents]
            if f"{root}/{dirname}/configuration.yang" in files:
                found.append(f"{dirname}/configuration.yang")
            if len(found) > 1:
                raise ValueError(f"ambiguous model inputs for {root}/{family}: {found}")
            if found:
                row.append(found[0])
            elif f"{root}/configuration.yang" in files:
                row.append("unattributed")
            else:
                row.append("missing")
        yield row


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("yang_clone", help="clone containing the pinned Juniper/yang commit")
    args = parser.parse_args()
    paths = subprocess.check_output(
        ["git", "-C", args.yang_clone, "ls-tree", "-r", "--name-only", YANG_COMMIT],
        text=True,
    )
    writer = csv.writer(sys.stdout, lineterminator="\n")
    writer.writerow(["source", "base", *FAMILIES])
    writer.writerows(inventory(paths.splitlines()))


if __name__ == "__main__":
    main()
