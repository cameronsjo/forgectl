## MODIFIED Requirements

### Requirement: Opt-in session telemetry
When `[bench] telemetry = true`, sessions started by `launch`, `resume`, `surface launch` and the `pr` reviewer SHALL receive `CLAUDE_CODE_ENABLE_TELEMETRY=1`, `OTEL_EXPORTER_OTLP_ENDPOINT` and `OTEL_EXPORTER_OTLP_PROTOCOL` (defaults `http://localhost:16317` and `grpc`, overridable in `[bench]`), `OTEL_METRICS_EXPORTER=otlp`, `OTEL_LOGS_EXPORTER=otlp` and `OTEL_METRICS_INCLUDE_SESSION_ID=true`. With telemetry off (the default) none of them MUST be injected.

#### Scenario: Telemetry off
- **WHEN** `[bench] telemetry` is unset and a session is launched
- **THEN** no OTLP variable is injected into its environment

#### Scenario: Telemetry on
- **WHEN** `[bench] telemetry = true` and `forgectl launch` starts a session
- **THEN** the session's environment holds the six telemetry variables
