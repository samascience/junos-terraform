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

With a clone containing the pinned commit (`--filter=blob:none --no-checkout` suffices), from the project root:

```sh
python3 scripts/release/family_inputs.py /path/to/yang | diff -u scripts/release/family-inputs.csv -
python3 scripts/release/es_fixture.py /path/to/yang /tmp/es-schema-slices
diff -ru terraform_provider/patch/testdata/releases /tmp/es-schema-slices
```

Inventory reads only Git trees. Fixture regeneration uses `pyang==2.7.1` on `PATH` and the repository's JTAF plugin. Each fixture records its three original module paths and SHA-256 digests; upstream identifies the repository license as Apache-2.0. Only schema facts for selected VLAN paths are retained, in source order. The fixtures capture an actual empty-leaf addition, another's removal, and a removed deprecated container. The tests consume the checked-in JSON offline. No device replies or full models are included.
