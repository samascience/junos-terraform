# Proposal

## Why

The generic provider can serve a full Junos model, but operators still have to build or select a binary per model. Issue #47 proposes one installable provider per family while retaining the ability to reject configuration that a device release does not support.

## What Changes

- Build a catalog of published YANG releases for MX, ES, EX, NFX, QFX and EVO; make gaps explicit.
- Advertise a stable family-wide Terraform contract. Select a release-specific XML model after a read-only device identity RPC.
- Enforce release-specific shapes and report deprecation while planning. Package checksummed CI candidates; do not publish to the public Registry.
- Keep current trimmed and full single-release generation available.

## Capabilities

### New Capabilities

- `family-provider`: reproducible release inputs, stable cross-release bindings, device selection, diagnostics and candidate distribution.

### Modified Capabilities

- `pyang-plugin`: preserve the declared YANG node status in schema JSON.

## Impact

The pyang emitter, schema compiler, generic protocol server, NETCONF client/mock, XML-to-HCL conversion and release builds are affected. Real-device qualification remains separate from fixture and mock coverage.
