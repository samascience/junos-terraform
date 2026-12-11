# Qualification ledger

The gated build emits one `coverage.json` per binary and `support-matrix.csv`
with one row for **every** pinned source/family intersection. `compiled` means
the catalog's reloaded projection matched its processed single-release model;
it does not certify the device. Missing/unattributed inputs, wrong OS flavors
and known invalid published modules have explicit reasons. Other releases
not listed are not exact models. A build/validation error fails the gate; it
does not convert the failed model into a supported fallback.

`runtime_selection` and `selected_base` describe how a device **already
identified as this family** would be treated: exact match, fallback to the
nearest earlier modeled base, or too old to configure. `no-base` and
`other-os` have no applicable selection. A fallback is not evidence that the
missing model, or any device running that release, was qualified.

Read the `mock` and `hardware` columns in the support matrix from **the same
candidate run**. Each row identifies the family and source, not a range of
tested devices. The separate two-release ES fixture test is not a full-model
or hardware result. For all six families, hardware identity (including
multi-RE), native choices, ordering, commit, refresh and destroy remain
unverified unless independently recorded for a specific device and checksum.

Real-device qualification is a separate, authorized lab exercise. Record the
candidate checksum, hardware model, actual release (including service/build
suffix), expected vs selected base, exact/fallback diagnostics and multi-RE
reply shape. Exercise native choice elements without `yang-compliant`, groups,
ordered lists, keys and deprecations. Compare plan, commit, refresh, re-plan
and destroy against the device; verify a rejected form performs no write.
Use redacted evidence and do not infer missing release or hardware coverage
from a successful install or mock. Ordering metadata before 18.1R1 in
particular needs independent verification (Juniper/yang#39).

The full-family CI job checks each staged binary with a separate loopback mock
reporting its newest modeled base. It installs the checked package, plans and
applies `system/host-name`, requires an empty second plan, destroys it and
checks the mock's XML. A successful job qualifies only that mock scenario.
