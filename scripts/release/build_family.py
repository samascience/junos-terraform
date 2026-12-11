"""Build one offline-installable family candidate; never publishes or contacts devices."""

import argparse
import csv
from functools import lru_cache
import gzip
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tarfile
from tempfile import TemporaryDirectory
import time
import zipfile

from family_inputs import BASE, FAMILIES, YANG_COMMIT, inventory, release_number
from junosterraform.provider_sources import write_provider_sources, write_schema_embed


HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]


def digest(path, opener=open):
    h = hashlib.sha256()
    with opener(path, "rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            h.update(chunk)
    return h.hexdigest()


def write_json(path, data):
    path.write_text(json.dumps(data, indent=2) + "\n")


def checked_inputs(entries):
    if not isinstance(entries, list) or not 1 <= len(entries) <= 64:
        raise ValueError("expected an array with 1 to 64 release models")
    seen = set()
    for item in entries:
        if not isinstance(item, dict) or set(item) != {"release", "schema"}:
            raise ValueError("expected {release, schema} per model")
        base = item["release"]
        if not isinstance(base, str) or not BASE.fullmatch(base) or base in seen:
            raise ValueError(f"invalid or duplicate base release: {base!r}")
        if not isinstance(item["schema"], str) or not Path(item["schema"]).is_file():
            raise ValueError(f"{base}: missing schema file: {item['schema']}")
        seen.add(base)
    return sorted(entries, key=lambda x: release_number(x["release"]))


def manifest_inputs(manifest):
    items = json.loads(manifest.read_text())
    if isinstance(items, list):
        for item in items:
            if isinstance(item, dict) and isinstance(item.get("schema"), str):
                item["schema"] = str((manifest.parent / item["schema"]).resolve())
    return checked_inputs(items)


def inventory_rows(clone, family):
    files = subprocess.check_output(
        ["git", "-C", clone, "ls-tree", "-r", "--name-only", YANG_COMMIT], text=True,
    ).splitlines()
    with (HERE / "family-inputs.csv").open(newline="") as stream:
        recorded = list(csv.reader(stream))
    if recorded != [["source", "base", *FAMILIES], *inventory(files)]:
        raise ValueError("pinned tree disagrees with family-inputs.csv; regenerate and review inventory")
    index = recorded[0].index(family)
    rows = [(row[0], row[1], row[index]) for row in recorded[1:]]
    available = {source for source, _, cell in rows if cell not in ("missing", "unattributed", "-")}
    stale = {source for f, source in reviewed_gaps() if f == family} - available
    if stale:
        raise ValueError(f"{family}: reviewed gap has no pinned input: {sorted(stale)}")
    return files, rows


@lru_cache(maxsize=1)
def reviewed_gaps():
    with (HERE / "family-gaps.csv").open(newline="") as stream:
        rows = list(csv.DictReader(stream))
    gaps = {(row["family"], row["source"]): row["reason"] for row in rows}
    if len(gaps) != len(rows) or any(f not in FAMILIES or not s or not reason for (f, s), reason in gaps.items()):
        raise ValueError("invalid or duplicate family-gaps.csv entry")
    return gaps


def gap_reason(source, family, cell):
    if cell in ("missing", "unattributed", "-"):
        return {"missing": "no published family configuration input",
                "unattributed": "unattributed configuration", "-": "other OS flavor"}[cell]
    return reviewed_gaps().get((family, source))


def yang_schema(clone, files, source, cell, family, base, excludes, output, work):
    modern = cell.startswith("native/conf-and-rpcs/")
    conf = Path(source, cell)
    common = Path(source, "native/conf-and-rpcs/common/models" if modern else "common")
    modules = sorted(p for p in files if p.endswith(".yang") and
                     (Path(p) == conf or Path(p).parent == conf))
    imports = sorted(p for p in files if p.endswith(".yang") and Path(p).parent == common)
    if not modules or not imports:
        raise ValueError(f"{source}/{cell}: missing configuration or common YANG modules")
    # Read exact committed blobs, not a possibly dirty checkout. Limit both the
    # archive and pyang's import search to this release, never RPC modules.
    conf_dir, dep_dir = work / "conf", work / "common"
    conf_dir.mkdir()
    dep_dir.mkdir()
    paths = {p: conf_dir / Path(p).name for p in modules}
    paths.update({p: dep_dir / Path(p).name for p in imports})
    with subprocess.Popen(["git", "-C", clone, "archive", YANG_COMMIT, "--", *paths],
                          stdout=subprocess.PIPE) as archive:
        with tarfile.open(fileobj=archive.stdout, mode="r|") as tar:
            for entry in tar:
                if entry.name in paths and entry.isfile():
                    with paths[entry.name].open("wb") as target:
                        shutil.copyfileobj(tar.extractfile(entry), target)
        if archive.wait() != 0:
            raise ValueError(f"git archive failed for {source}/{cell}")
    raw = work / "raw.json"
    env = {k: v for k, v in os.environ.items() if k not in ("YANG_MODPATH", "YANG_INSTALL", "PYANG_PLUGINPATH")}
    env["HOME"] = str(work)
    with raw.open("wb") as stream:
        subprocess.run(["pyang", "--plugindir", ROOT / "jtaf_pyang_plugin", "-f", "jtaf",
                        "-p", os.pathsep.join(map(str, (dep_dir, conf_dir))),
                        *(paths[p] for p in modules)], cwd=work, env=env, stdout=stream, check=True)
    subprocess.run([sys.executable, ROOT / "junosterraform/jtaf-provider",
                    "--generic", "--groups", "-j", raw, "-t", family, "--yang-release", base,
                    "--schema-only", output, *(arg for p in excludes for arg in ("--exclude", p))],
                   check=True)


def pinned_inputs(clone, family, excludes, work):
    files, rows = inventory_rows(clone, family)
    inputs, coverage = [], []
    for source, base, cell in rows:
        gap = gap_reason(source, family, cell)
        row = {"source": source, "base": base, "input": cell}
        coverage.append(row)
        if gap:
            row.update(status="not-modeled", reason=gap)
            continue
        print(f"Processing {family} {source}/{cell}", flush=True)
        out = work / f"{base}.json.gz"
        with TemporaryDirectory(dir=work) as tmp:
            yang_schema(clone, files, source, cell, family, base, excludes, out, Path(tmp))
        inputs.append({"release": base, "schema": str(out)})
        row.update(status="compiled", processed_sha256=digest(out, gzip.open))
    return checked_inputs(inputs), coverage


def registry_source(directory, family, initialize):
    seed = directory / f"{family}.seed.json"
    published = directory / f"{family}.json.gz"
    if published.exists() and seed.exists():
        raise ValueError(f"{family}: both published and seed registries exist; remove the obsolete seed")
    if published.is_file():
        # The compiler emits compact JSON with fields first-level. Refuse an
        # accidentally empty published snapshot without parsing the full tree.
        with gzip.open(published, "rb") as stream:
            if not re.search(rb'"fields"\s*:\s*\[\s*\{', stream.read(4096)):
                raise ValueError(f"{published}: expected a nonempty compiler-generated binding registry")
        return published
    if not seed.is_file():
        raise ValueError(f"{family}: missing binding registry; refusing to reset published names")
    if not initialize:
        raise ValueError(f"{family}: first build requires --initialize-registry; review and commit its bindings")
    if json.loads(seed.read_text()) != {"version": 1, "family": family, "fields": []}:
        raise ValueError(f"{seed}: invalid unpublished seed")
    return seed


def stage_registry(source, destination):
    if source.suffix == ".gz":
        shutil.copyfile(source, destination)
    else:
        with source.open("rb") as src, destination.open("wb") as dst:
            with gzip.GzipFile(filename="", fileobj=dst, mode="wb", mtime=0) as compressed:
                shutil.copyfileobj(src, compressed)


def measure_compile(tree, work, arguments, result):
    command = ["go", "run", "./cmd/compileschema", *arguments, result]
    rss = work / "peak-rss"
    if sys.platform in ("linux", "darwin") and Path("/usr/bin/time").is_file():
        flags = ["-l"] if sys.platform == "darwin" else ["-f", "%M"]
        command = ["/usr/bin/time", *flags, "-o", rss, *command]
    start = time.monotonic()
    subprocess.run(command, cwd=tree, check=True)
    stats = {"compressed_bytes": result.stat().st_size,
             "compile_wall_seconds": round(time.monotonic() - start, 3)}
    if rss.exists():
        report = rss.read_text()
        if sys.platform == "darwin":
            peak = re.search(r"^\s*(\d+)\s+maximum resident set size$", report, re.MULTILINE)
            if not peak:
                raise ValueError(f"{rss}: missing maximum resident set size")
            stats["compile_peak_rss_kib"] = int(peak[1]) // 1024
        else:
            stats["compile_peak_rss_kib"] = int(report)
        rss.unlink()
    return stats


def mirror_package(tree, dist, family, version):
    platform = subprocess.check_output(["go", "env", "GOOS", "GOARCH"], text=True).split()
    goos, goarch = platform
    name = f"terraform-provider-junos-{family}"
    binary = tree / (f"{name}_v{version}" + (".exe" if goos == "windows" else ""))
    subprocess.run(["go", "build", "-trimpath", "-buildvcs=false", "-o", binary, "."],
                   cwd=tree, check=True)
    mirror = dist / "mirror/registry.terraform.io/juniper" / f"junos-{family}"
    mirror.mkdir(parents=True)
    package = mirror / f"{name}_{version}_{goos}_{goarch}.zip"
    with zipfile.ZipFile(package, "w") as archive, binary.open("rb") as src:
        entry = zipfile.ZipInfo(binary.name)  # fixed timestamp
        entry.create_system = 3
        entry.external_attr = 0o100755 << 16
        entry.compress_type = zipfile.ZIP_DEFLATED
        with archive.open(entry, "w") as dst:
            shutil.copyfileobj(src, dst)
        license_file = zipfile.ZipInfo("LICENSE")
        license_file.external_attr = 0o100644 << 16
        archive.writestr(license_file, (ROOT / "LICENSE").read_bytes(), compress_type=zipfile.ZIP_DEFLATED)
    return f"{goos}_{goarch}"


def build(args):
    family, output = args.family, args.output.resolve()
    if args.version == "0.0.0" or not re.fullmatch(r"(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)", args.version):
        raise ValueError("--version must be a numeric x.y.z candidate version greater than 0.0.0")
    if args.registry and not args.manifest:
        raise ValueError("--registry override is only allowed with --manifest")
    if args.exclude and args.manifest:
        raise ValueError("--exclude cannot modify already processed --manifest inputs")
    previous = args.registry or registry_source(HERE / "registries", family, args.initialize_registry)
    if not previous.is_file():
        raise ValueError(f"missing prior registry {previous}")
    output.mkdir(parents=True, exist_ok=False)
    tree = output / f"terraform-provider-junos-{family}"
    # Nothing is exposed under dist/ until the complete build and checksums succeed.
    with TemporaryDirectory(dir=output) as temp:
        work = Path(temp)
        dist = work / "dist"
        dist.mkdir()
        if args.manifest:
            inputs = manifest_inputs(args.manifest)
            coverage = [{"base": i["release"], "status": "compiled",
                         "file_sha256": digest(i["schema"])} for i in inputs]
        else:
            inputs, coverage = pinned_inputs(args.yang_clone, family, args.exclude, work)
        source_manifest = work / "inputs.json"
        write_json(source_manifest, inputs)
        reg = dist / f"{family}.json.gz"
        stage_registry(previous, reg)
        write_provider_sources(tree, family)
        catalog = tree / "schema.bin.gz"
        metrics = {"family": measure_compile(
            tree, work, ["family", family, source_manifest, reg], catalog)}
        latest = inputs[-1]
        metrics["single_release"] = {"release": latest["release"], **measure_compile(
            tree, work, [latest["schema"]], output / "latest-single.bin.gz")}
        fingerprint = f"family-{family}-{digest(catalog, gzip.open)[:16]}"
        write_schema_embed(tree, family, fingerprint)
        platform = mirror_package(tree, dist, family, args.version)
        shutil.copyfile(catalog, dist / "catalog.bin.gz")
        shutil.copyfile(HERE / "INSTALL.md", dist / "INSTALL.md")
        shutil.copyfile(HERE / "QUALIFICATION.md", dist / "QUALIFICATION.md")
        write_json(dist / "coverage.json", {
            "family": family, "version": args.version, "platform": platform,
            "source": "Juniper/yang" if args.yang_clone else "preprocessed manifest (scope supplied by caller)",
            "yang_commit": YANG_COMMIT if args.yang_clone else None,
            "schema_profile": "full model, groups included, native choices" if args.yang_clone else "caller-supplied",
            "tools": {
                "python": sys.version.split()[0],
                "go": subprocess.check_output(["go", "version"], text=True).strip(),
                "pyang": subprocess.check_output(["pyang", "--version"], text=True).strip() if args.yang_clone else None,
            },
            "compile_metrics": metrics,
            "generator_commit": subprocess.check_output(
                ["git", "-C", ROOT, "rev-parse", "HEAD"], text=True).strip(),
            "fingerprint": fingerprint, "excluded_paths": args.exclude,
            "prior_registry_file_sha256": digest(previous),
            "hardware_qualification": "not tested", "mock_qualification": "not tested by this build",
            "models": coverage,
        })
        checksums = [f"{digest(p)}  {p.relative_to(dist).as_posix()}\n"
                     for p in sorted(dist.rglob("*")) if p.is_file()]
        (dist / "SHA256SUMS").write_text("".join(checksums))
        dist.rename(output / "dist")
    print(f"Candidate ready: {output / 'dist'}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("family", choices=FAMILIES)
    source = parser.add_mutually_exclusive_group(required=True)
    source.add_argument("--yang-clone", type=Path, help="Juniper/yang clone containing the pinned commit")
    source.add_argument("--manifest", type=Path, help="array of {release,schema} preprocessed JSON inputs")
    parser.add_argument("--output", type=Path, required=True, help="new output directory (must not exist)")
    parser.add_argument("--registry", type=Path, help="existing registry for a local manifest build")
    parser.add_argument("--initialize-registry", action="store_true", help="explicitly allow a checked-in unpublished seed")
    parser.add_argument("--exclude", action="append", default=[], metavar="PATH")
    parser.add_argument("--version", default="0.1.0", help="Terraform candidate package version")
    try:
        build(parser.parse_args())
    except (OSError, ValueError, subprocess.CalledProcessError, tarfile.TarError) as err:
        parser.exit(1, f"build_family: {err}\n")


if __name__ == "__main__":
    main()
