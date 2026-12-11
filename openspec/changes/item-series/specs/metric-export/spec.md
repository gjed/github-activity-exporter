## ADDED Requirements

### Requirement: Configurable cardinality limit

The system SHALL read the integer `export.cardinality_limit`, the maximum number of attribute sets, counted across all targets, that the product MeterProvider keeps per instrument in a collection. Beyond it the SDK SHALL fold the remaining sets into one series with `otel.metric.overflow="true"`. It SHALL default to 2000, the SDK default, and MUST be at least 1.

#### Scenario: Default limit

- **WHEN** `export.cardinality_limit` is not configured
- **THEN** each instrument keeps at most 2000 attribute sets

#### Scenario: Raised limit

- **WHEN** `export.cardinality_limit` is 5000 and an instrument has 3000 attribute sets
- **THEN** all 3000 are exported and no `otel.metric.overflow` series exists

#### Scenario: Invalid limit is fatal

- **WHEN** `export.cardinality_limit` is `0` or negative
- **THEN** startup fails with an error naming `export.cardinality_limit`
