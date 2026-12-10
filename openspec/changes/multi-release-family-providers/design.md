# Design

## Context

The generic server advertises its protocol schema before it receives a provider configuration. The patch engine and XML converters currently use the same compiled `patch.Schema`. Published YANG layouts differ across OS releases; a directory is not evidence that its contents compile or work on hardware.

## Goals / Non-Goals

Support six family binaries and preserve existing single-release workflows. Do not auto-detect NETCONF choice encoding, sign Registry releases, or claim hardware qualification from mock tests.

## Decisions

1. Inventory source trees at one Juniper/yang commit. Distinguish discoverable inputs, compiled models, known gaps and hardware qualification. Start with ES 25.2R1 and 25.4R1 fixtures. Coordinate release discovery/packaging with #172 rather than maintaining a parallel release orchestrator.
2. Extend the compiler with a separate family format. Per XML node, keep the newest containing release's shape, a 64-bit membership mask, and masked alternate shapes. Store child order differences per parent. Preserve empty type, including typedefs, and effective status through choice flattening. Refuse a 65th distinct base instead of silently evicting an old release.
3. Generate one offline union schema from a per-family append-only binding registry. On initial publication only, fold empty-leaf/presence-container and leaf/leaf-list into the wider form; on simpler releases enforce the equivalent subset. Keep other shapes separate using YANG-kind suffixes. Preserve old state/HCL, guard name collisions and share bindings with `jtaf-xml2tf`.
4. Bind an immutable release projection to each configured client. Read its structured identity over NETCONF and normalize numeric base releases; reject mismatches, ambiguous replies and releases older than the oldest model. Warn with actual and selected release on fallback. No network is needed for schema or offline validation.
5. Plan against configured values, defer value-dependent checks on unknowns, and revalidate before writes. Use the same projection for reads, diff, write and destroy. A saved plan must not silently switch release on apply. Keep unmodeled device configuration out of deletion diffs.

## Risks / Trade-offs

- **Compatibility:** CRC16-like name collisions, inactive forms and changes to keys or child order need projection and upgrade tests, not only compiler counts.
- **Scale:** Groups duplicate much of a full model. Measure each family's catalog, memory and plan cost relative to its single-release baseline; do not keep every release tree in memory.
- **Verification:** Run two aliases against different mock releases with one binary. Real family identification, multi-RE behavior, native XML acceptance, ordering and commit/readback need lab evidence before a hardware support claim. Ship coverage and known gaps with each candidate.
