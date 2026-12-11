# Family model baselines

`family-inputs.csv` inventories [Juniper/yang](https://github.com/Juniper/yang/tree/7a619c35c7d59d87fc224d96bd215aaa4e02ed25) at commit `7a619c35c7d59d87fc224d96bd215aaa4e02ed25`. Each non-marker cell is a native configuration module directory or monolithic file relative to `source`. It is an **input candidate**, not a compiled, supported or hardware-qualified release. In classic layouts the generic `junos` model is the MX candidate; `junos-es` is the SRX model. Evolved has a separate source even when its numeric base matches classic.

| Cell | Meaning |
|---|---|
| `-` | Different OS flavor |
| `missing` | No recognized native configuration input for this family at this source |
| `unattributed` | Upstream supplied a configuration file without family directories; do not guess a family |
| `unknown` (base) | Upstream directory has a train but no R number |

Model compilation is a separate gate. In particular, [Juniper/yang#36](https://github.com/Juniper/yang/issues/36) reports validation failures for 22.4R1, 23.1R1 and 23.2R1; [Juniper/yang#37](https://github.com/Juniper/yang/issues/37) reports a bad list key in 24.2R1.17. [Juniper/yang#39](https://github.com/Juniper/yang/issues/39) describes inconsistent ordering metadata, especially before 18.1R1. Do not repair these inputs silently or treat a newer patch level as a different base release. Configuration inputs exclude RPC modules.

## Reproduce the inventory and fixtures

`family-gaps.csv` records all family-specific failures reproduced with
pyang against the pinned source. A source may be invalid for one family and
usable for another. These rows are excluded explicitly and appear with their
reason in the support matrix; unrecognized compilation failures still fail
the candidate build.

With a clone containing the pinned commit (`--filter=blob:none --no-checkout` suffices), from the project root:

```sh
python3 scripts/release/family_inputs.py /path/to/yang | diff -u scripts/release/family-inputs.csv -
python3 scripts/release/es_fixture.py /path/to/yang /tmp/es-schema-slices
diff -ru terraform_provider/patch/testdata/releases /tmp/es-schema-slices
```

Inventory reads only Git trees. Fixture regeneration uses `pyang==2.7.1` on `PATH` and the repository's JTAF plugin. Each fixture records its three original module paths and SHA-256 digests; upstream identifies the repository license as Apache-2.0. Only schema facts for selected VLAN paths are retained, in source order. The fixtures capture an actual empty-leaf addition, another's removal, and a removed deprecated container. The tests consume the checked-in JSON offline. No device replies or full models are included.

## Build a family candidate (opt-in)

From a checkout with Python, Go (see `terraform_provider/go.mod`), and the
generator installed (`python -m pip install -e . pyang==2.7.1`):

```sh
# Small ES schema slices; no upstream YANG or device access needed.
python scripts/release/build_family.py es --manifest scripts/release/fixtures/es-inputs.json \
  --registry scripts/release/fixtures/es-registry.json --output es-fixture
bash scripts/release/check_install.sh es-fixture/dist fixture-install
(cd es-fixture/terraform-provider-junos-es && \
  go run ./cmd/compileschema export schema.bin.gz 25.2R1 ../es-schema.json.gz)
jtaf-xml2tf --family-schema es-fixture/es-schema.json.gz -t es \
  -x scripts/release/fixtures/router.xml -d fixture-hcl
export TF_CLI_CONFIG_FILE="$PWD/fixture-install/terraform.rc"
terraform -chdir=fixture-hcl init -backend=false -input=false
terraform -chdir=fixture-hcl validate

# Full catalog; the clone need not have a working tree.
git clone --filter=blob:none --no-checkout https://github.com/Juniper/yang.git yang
python scripts/release/build_family.py es --yang-clone yang --initialize-registry \
  --version 0.1.0 --output es-candidate
```

The same command accepts `mx`, `es`, `ex`, `nfx`, `qfx`, `evo`. It produces
**one binary per family**, not per release. It reads committed blobs from the
pinned tree, checks the inventory and feeds each usable release to pyang and
the existing `jtaf-provider --generic --groups` native-choice transformations.
Repeat `--exclude PATH` for deliberate scope reductions; missing paths are
errors. No `--ignore-errors`, broad skip-on-failure, download of unpinned
modules, device connection or registry publication. Each output directory
must be new to avoid stale/partial candidates. Full models are expensive.

A manifest is a JSON array, for example
`[{"release":"25.2R1","schema":"processed.json.gz"}]`. Paths are relative to
the manifest (or absolute). Supply **already processed** single-release
schemas, not raw YANG or catalogs. To process one pyang JSON use
`jtaf-provider -t es --generic --groups -j raw.json --schema-only processed.json.gz`.
Plain or gzipped schemas work. Preprocessed inputs are separately labeled:
their content and scope are the caller's responsibility. The driver invokes
the same family compiler and package builder in both modes. Normal trimmed
and single-release commands are unchanged.

### Binding registry lifecycle

`registries/<family>.seed.json` is a reviewed empty **unpublished** registry.
Its use requires `--initialize-registry`; a missing registry never silently
initializes a new one. The compiler updates a **copy**. After the first full
candidate build, review `dist/<family>.json.gz`, commit it at
`scripts/release/registries/<family>.json.gz` and delete the corresponding seed
in the **same change** before publishing/distributing a stable contract.
Never use fixture output as the published registry. Later candidates use that
checked-in registry automatically; check in the updated snapshot on every
accepted release. Do not delete, truncate or regenerate it from scratch.
The CI workflow is read-only and does not commit anything for you. For an
offline upgrade test, use `--manifest ... --registry /path/to/prior.json[.gz]`.

### Gates and artifacts

Dispatch **Six family provider candidates** with `build_all=true`; only set
`initialize_unpublished=true` for a deliberate first build. CI builds the
native runner platform, verifies each checksum/offline mirror install/schema,
and collects six artifacts plus a combined support matrix. It uses no secrets
and does not publish to the Registry. A catalog compiler mismatch or any
unexpected pyang failure fails the job. See [installation and XML-to-HCL
export](INSTALL.md) and [coverage versus lab qualification](QUALIFICATION.md).
The small fixture CI job is independent; it is not evidence that the full
corpus, performance or any hardware has been qualified. Each coverage manifest
records compressed catalog size versus the latest modeled single-release
binary schema, wall time of both compiler invocations (`go run`, including
cache/tool startup), and peak RSS on macOS and Linux runners with
`/usr/bin/time` (GNU `time` on Linux). The
exact single-release schema is retained at `OUTPUT/latest-single.bin.gz` for
comparative testing and is not included in the candidate distribution.
Use a package version strictly greater than `0.0.0`: Terraform does not
install that version from a filesystem mirror. The offline install job logs
Terraform's schema-request time and RSS. `family-provider-cost-<family>`
compares cold provider schema, configuration, minimal create-plan time and
peak process RSS for the family catalog versus the latest single-release
model. Each runs in a fresh process with the same configuration and an
in-memory identity; these plan timings exclude Terraform Core and the network.
