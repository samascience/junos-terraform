"""Merge the six pinned-input coverage manifests into one qualification matrix."""

import argparse
import csv
import json
from pathlib import Path
import sys

from family_inputs import FAMILIES, YANG_COMMIT, release_number


def selection(row, models):
    if row["input"] == "-":
        return "other-os", ""
    if row["base"] == "unknown":
        return "no-base", ""
    device = release_number(row["base"])
    for version, base in models:
        if version <= device:
            return ("exact" if version == device else "fallback"), base
    return "too-old", ""


def write_matrix(paths, stream, latest_mock_verified=False):
    families = {}
    for path in paths:
        coverage = json.loads(path.read_text())
        family = coverage["family"]
        if family in families or coverage["yang_commit"] != YANG_COMMIT:
            raise ValueError(f"{path}: duplicated family or wrong input commit")
        families[family] = coverage
    if set(families) != set(FAMILIES):
        raise ValueError("matrix requires exactly one pinned candidate per family")
    with Path(__file__).with_name("family-inputs.csv").open(newline="") as source:
        inventory = list(csv.DictReader(source))
    writer = csv.writer(stream, lineterminator="\n")
    writer.writerow(["family", "source", "base", "input", "status", "gap_reason",
                     "runtime_selection", "selected_base", "mock", "hardware"])
    for family in FAMILIES:
        coverage = families[family]
        rows = coverage["models"]
        keys = [(r["source"], r["base"], r["input"]) for r in rows]
        if keys != [(r["source"], r["base"], r[family]) for r in inventory]:
            raise ValueError(f"{family}: incomplete or mismatched inventory rows")
        models = sorted(((release_number(r["base"]), r["base"]) for r in rows if r["status"] == "compiled"),
                        reverse=True)
        if not models:
            raise ValueError(f"{family}: no modeled releases")
        for row in rows:
            if row["status"] != "compiled" and not (row["status"] == "not-modeled" and row.get("reason")):
                raise ValueError(f"{family} {row['source']}: missing qualification or gap reason")
            mock = coverage["mock_qualification"]
            if latest_mock_verified and row["status"] == "compiled" and row["base"] == models[0][1]:
                mock = "staged install, create, refresh, no-op replan and destroy passed"
            writer.writerow([family, row["source"], row["base"], row["input"], row["status"],
                             row.get("reason", ""), *selection(row, models), mock,
                             coverage["hardware_qualification"]])


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--latest-mock-verified", action="store_true",
                        help="record the latest-base lifecycle for all six candidates only after those checks pass")
    parser.add_argument("manifests", nargs="+", type=Path)
    args = parser.parse_args()
    write_matrix(args.manifests, sys.stdout, args.latest_mock_verified)
