## ADDED Requirements

### Requirement: Preserve declared node status
The emitter SHALL preserve explicit `current`, `deprecated` and `obsolete` status on data nodes and on choice/case ancestors. An absent status SHALL remain absent, with current as the consumer default.

#### Scenario: An empty leaf below a deprecated ancestor
- **WHEN** a deprecated container contains an empty leaf without a status
- **THEN** the JSON records the container status and the leaf's empty type independently, without inventing a declaration on the leaf.
