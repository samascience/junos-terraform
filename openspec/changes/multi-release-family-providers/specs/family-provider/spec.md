## Purpose

Allow one installable Junos Terraform provider per device family to present stable configuration attributes while respecting the connected device's release.

## ADDED Requirements

### Requirement: Reproducible family models
A family catalog SHALL enumerate pinned source inputs and gaps, and project each included release's node membership, shape, status and relative child order losslessly.

#### Scenario: A node was removed and reintroduced
- **WHEN** projecting a release in which the node is absent
- **THEN** the node is not present even though it exists in both older and newer modeled releases.

### Requirement: Stable public attribute bindings
Published names and Terraform value shapes SHALL remain compatible; a later type-changing form SHALL have a distinct kind-suffixed name bound to the same XML element.

#### Scenario: Initially compatible forms
- **WHEN** a leaf and leaf-list are unified on first publication
- **THEN** both use one list attribute and the leaf release accepts exactly one item when configured.

### Requirement: Runtime family and release selection
The provider SHALL expose its union schema offline and select an XML view independently for each connected instance, rejecting unidentifiable or mismatched devices. It SHALL normalize numeric base releases and warn when falling back to the nearest earlier model.

#### Scenario: No earlier model
- **WHEN** a device reports a release before the family's first modeled release
- **THEN** configuration fails without making changes on the device.

### Requirement: Release-aware plan diagnostics
The provider SHALL reject configured nodes or forms absent from the selected release and warn on configured deprecated nodes or their descendants, naming the attribute and release.

#### Scenario: An attribute exists in the union but not on this release
- **WHEN** the user's configuration sets that attribute
- **THEN** planning reports an error on its path without sending a configuration change.

### Requirement: Installable family candidates
The build SHALL package checksummed candidates for MX, ES, EX, NFX, QFX and EVO with groups, native choice XML and an explicit coverage manifest.

#### Scenario: Skipped published input
- **WHEN** a published release's YANG cannot be used
- **THEN** the distribution reports the gap and does not advertise an exact model for that release.
