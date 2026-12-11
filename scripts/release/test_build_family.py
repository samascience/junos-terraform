import csv
import gzip
import io
import json
import subprocess
import sys

import pytest

import build_family as build
from coverage_matrix import selection
from family_inputs import release_number
from coverage_matrix import write_matrix


def test_pinned_input_uses_committed_blobs_and_shared_transformations(tmp_path, monkeypatch):
    repo = tmp_path / "yang"
    base = "25.2R1"
    source = "25.2/25.2R1-EVO"
    cell = "native/conf-and-rpcs/conf/models"
    modules = repo / source / cell
    common = repo / source / "native/conf-and-rpcs/common/models"
    modules.mkdir(parents=True)
    common.mkdir(parents=True)
    (common / "labels.yang").write_text("""
        module labels { namespace "urn:labels"; prefix l; typedef label { type string; } }
    """)
    conf = modules / "conf.yang"
    conf.write_text("""
        module conf {
          namespace "urn:config"; prefix c; import labels { prefix l; }
          container configuration {
            leaf version { type string; }
            list groups { key name; leaf name { type l:label; } }
            leaf-list apply-groups { type string; }
            leaf unwanted { type string; }
            container action {
              leaf choice-ident { type enumeration { enum exact; enum accept; } }
              leaf choice-value { type string; }
              leaf a-b { type string; } leaf a_b { type string; }
            }
          }
        }
    """)
    subprocess.run(["git", "init", "-q", repo], check=True)
    subprocess.run(["git", "-C", repo, "add", "."], check=True)
    tree = subprocess.check_output(["git", "-C", repo, "write-tree"], text=True).strip()
    monkeypatch.setattr(build, "YANG_COMMIT", tree)
    files = subprocess.check_output(["git", "-C", repo, "ls-files"], text=True).splitlines()
    conf.write_text("invalid uncommitted input")
    output = tmp_path / "processed.json.gz"
    build.yang_schema(repo, files, source, cell, "evo", base, ["unwanted"], output, tmp_path)
    with gzip.open(output) as stream:
        model = json.load(stream)
    config, = model["root"]["children"]
    children = {c["name"]: c for c in config["children"]}
    assert set(children) == {"apply-groups", "groups", "action"}
    assert {c["name"] for c in children["action"]["children"]} == {"exact", "accept", "a-b", "a_b"}
    # Pinning the invalid blob must fail, not remove that release from the catalog.
    subprocess.run(["git", "-C", repo, "add", "."], check=True)
    tree = subprocess.check_output(["git", "-C", repo, "write-tree"], text=True).strip()
    monkeypatch.setattr(build, "YANG_COMMIT", tree)
    work = tmp_path / "next"
    work.mkdir()
    with pytest.raises(subprocess.CalledProcessError):
        build.yang_schema(repo, files, source, cell, "evo", base, [], work / "out.json.gz", work)


def test_only_documented_pyang_failures_are_skipped():
    assert "deprecated grouping" in build.gap_reason("17.2/17.2R1", "mx", "junos/configuration.yang")
    assert build.gap_reason("17.2/17.2R1", "ex", "junos-ex/configuration.yang") is None
    assert "unified-edge" in build.gap_reason("18.2/18.2R1", "mx", "junos/conf")
    assert build.gap_reason("18.2/18.2R1", "nfx", "junos-nfx/conf") is None
    assert build.gap_reason("23.1/23.1R1", "mx", "junos/conf").endswith("#36)")
    for family in ("es", "nfx"):
        assert build.gap_reason("24.2/24.2R1.17", family, "models").endswith("#37)")
    assert build.gap_reason("24.2/24.2R1.17", "qfx", "models") is None
    assert build.gap_reason("24.2/24.2R1-EVO", "evo", "models") is None


def test_coverage_matrix_keeps_source_gaps_separate_from_runtime_selection():
    bases = ("24.2R10", "24.2R2")
    models = [(release_number(base), base) for base in bases]
    for cell, base, expected in (
        ("models", "24.2R10", ("exact", "24.2R10")),
        ("missing", "24.2R9", ("fallback", "24.2R2")),
        ("unattributed", "17.1R1", ("too-old", "")),
        ("unattributed", "unknown", ("no-base", "")),
        ("-", "24.2R9", ("other-os", "")),
    ):
        assert selection({"base": base, "input": cell}, models) == expected


def test_manifest_paths_and_duplicate_models(tmp_path):
    schema = tmp_path / "device.json"
    schema.write_text("{}")
    path = tmp_path / "inputs.json"
    model = {"release": "25.2R1", "schema": schema.name}
    path.write_text(json.dumps([model]))
    assert build.manifest_inputs(path)[0]["schema"] == str(schema)
    path.write_text(json.dumps([model, model]))
    with pytest.raises(ValueError, match="duplicate"):
        build.manifest_inputs(path)
    path.write_text(json.dumps([{"release": "25.2R1", "schema": "absent"}]))
    with pytest.raises(ValueError, match="missing schema"):
        build.manifest_inputs(path)


def test_uninstallable_zero_version_is_rejected_before_build(tmp_path):
    output = tmp_path / "candidate"
    result = subprocess.run([sys.executable, build.HERE / "build_family.py", "es",
                             "--manifest", build.HERE / "fixtures/es-inputs.json", "--output", output,
                             "--version", "0.0.0"], capture_output=True, text=True)
    assert result.returncode != 0 and "greater than 0.0.0" in result.stderr
    assert not output.exists()


def test_registry_requires_deliberate_bootstrap_and_does_not_reset(tmp_path):
    with pytest.raises(ValueError, match="missing binding registry"):
        build.registry_source(tmp_path, "mx", True)
    seed = tmp_path / "mx.seed.json"
    seed.write_text('{"version":1,"family":"mx","fields":[]}')
    with pytest.raises(ValueError, match="first build"):
        build.registry_source(tmp_path, "mx", False)
    assert build.registry_source(tmp_path, "mx", True) == seed
    published = tmp_path / "mx.json.gz"
    build.stage_registry(seed, published)
    with pytest.raises(ValueError, match="both published and seed"):
        build.registry_source(tmp_path, "mx", True)
    seed.unlink()
    with pytest.raises(ValueError, match="nonempty"):
        build.registry_source(tmp_path, "mx", True)


def test_combined_matrix_cannot_hide_a_missing_source(tmp_path):
    with (build.HERE / "family-inputs.csv").open(newline="") as stream:
        inventory = list(csv.DictReader(stream))
    paths = []
    for family in build.FAMILIES:
        path = tmp_path / f"{family}.json"
        paths.append(path)
        path.write_text(json.dumps({
            "family": family, "yang_commit": build.YANG_COMMIT,
            "mock_qualification": "fixture", "hardware_qualification": "not tested",
            "models": [{"source": row["source"], "base": row["base"], "input": row[family],
                        **({"status": "compiled"} if row["base"] == "25.2R1" and row[family] != "-"
                           else {"status": "not-modeled", "reason": "fixture"})} for row in inventory],
        }))
    matrix = io.StringIO()
    write_matrix(paths, matrix, latest_mock_verified=True)
    matrix.seek(0)
    rows = list(csv.DictReader(matrix))
    assert any(r["input"] == "unattributed" and r["gap_reason"] == "fixture" for r in rows)
    verified = [r for r in rows if r["mock"].endswith("passed")]
    assert len(verified) == len(build.FAMILIES)
    assert all(r["base"] == "25.2R1" and r["runtime_selection"] == "exact" for r in verified)
    data = json.loads(paths[0].read_text())
    del data["models"][0]
    paths[0].write_text(json.dumps(data))
    with pytest.raises(ValueError, match="incomplete"):
        write_matrix(paths, io.StringIO())
