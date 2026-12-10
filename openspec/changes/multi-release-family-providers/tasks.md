# Tasks

## 1. Release input baselines

- [x] 1.1 Inventory pinned Juniper/yang family inputs and explicit source gaps; verify the inventory can be reproduced without reading model blobs.
- [x] 1.2 Extract compact ES fixtures from two published bases; verify their source and reproducibility independently of synthetic shape tests.
- [x] 1.3 Preserve status and empty-leaf evidence in single-release compilation, including through flattened choices; test pyang JSON and Go binary round trips.

## 2. Family catalog

- [ ] 2.1 Implement membership and masked shape/order overrides; compare complete projections with the individual release models.
- [ ] 2.2 Verify determinism, malformed-input handling, the 64-release boundary and backwards loading.

## 3. Stable Terraform bindings

- [ ] 3.1 Implement the append-only registry and offline union schema; verify HCL and prior state across successive builds.
- [ ] 3.2 Use the same bindings in XML/value and XML/HCL conversion; test compatible subsets, collisions and exact XML.

## 4. Runtime selection and validation

- [ ] 4.1 Implement identity probing and scoped selection; verify exact, fallback, mismatch, ambiguous, stale and too-old identities.
- [ ] 4.2 Enforce plan diagnostics and guarded CRUD; run a two-alias Terraform lifecycle with one binary, including no writes on refusal.

## 5. Distributable candidates

- [ ] 5.1 Build, checksum and install six candidates with manifests and operator instructions; compare full-corpus projections and performance with single-release baselines.
- [ ] 5.2 Deliver a lab qualification matrix that distinguishes real-device results from mock coverage.
