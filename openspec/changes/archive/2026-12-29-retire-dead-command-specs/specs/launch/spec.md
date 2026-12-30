## ADDED Requirements

### Requirement: Launch profile injection
When `[proxy] launch_profile` names a profile, `launch`, `resume`, `surface launch`, and the `pr` reviewer MUST inject that profile into the harness environment: set fields in both spellings, omitted fields removed. A launch profile's own `env` SHALL override the injected values, and a proxy variable it sets in only one spelling SHALL replace both injected spellings.

#### Scenario: Stale shell value
- **WHEN** the shell exports `ALL_PROXY` and the launch profile omits `all_proxy`
- **THEN** the harness starts without `ALL_PROXY` or `all_proxy`

#### Scenario: Profile env overrides one spelling
- **WHEN** the launch profile injects `https_proxy` and `[launch.defaults] env` sets `HTTPS_PROXY`
- **THEN** the harness starts with both `HTTPS_PROXY` and `https_proxy` set to the `env` value

### Requirement: Launch profile refusals exit 2
A launch MUST refuse with exit 2, before anything is written to disk, when `launch_profile` names no configured profile, names one that sets no values, sets a proxy with no `no_proxy`, or carries `user:pass@` credentials in a proxy URL. The error MUST NOT print the value.

#### Scenario: Missing no_proxy
- **WHEN** the launch profile sets `https_proxy` but no `no_proxy`
- **THEN** `forgectl launch` exits 2 and tells the operator to add `no_proxy` with `localhost` and `127.0.0.1`

#### Scenario: Credentials in URL
- **WHEN** the launch profile sets `http_proxy = "http://u:p@proxy:8080"`
- **THEN** the launch exits 2 without showing the URL

### Requirement: Proxy values stay off display surfaces
Proxy values MUST NOT be logged or rendered by any forgectl display surface: `forgectl config` redacts them, and `launch which` shows only variable names.

#### Scenario: Inspect a launch
- **WHEN** a launch profile is in effect and the operator runs `forgectl launch which`
- **THEN** the injected proxy variable names appear and none of their values do

### Requirement: Opt-in session telemetry
When `[bench] telemetry = true`, sessions started by `launch`, `resume`, `surface launch` and the `pr` reviewer SHALL receive `CLAUDE_CODE_ENABLE_TELEMETRY=1`, `OTEL_EXPORTER_OTLP_ENDPOINT` and `OTEL_EXPORTER_OTLP_PROTOCOL` (defaults `http://localhost:16317` and `grpc`, overridable in `[bench]`), `OTEL_METRICS_EXPORTER=otlp`, `OTEL_LOGS_EXPORTER=otlp` and `OTEL_METRICS_INCLUDE_SESSION_ID=true`. With telemetry off (the default) none of them MUST be injected.

#### Scenario: Telemetry off
- **WHEN** `[bench] telemetry` is unset and a session is launched
- **THEN** no OTLP variable is injected into its environment

#### Scenario: Telemetry on
- **WHEN** `[bench] telemetry = true` and `forgectl launch` starts a session
- **THEN** the session's environment holds the six telemetry variables

### Requirement: Launch profile overrides injected telemetry
A launch profile's own `env` value SHALL take precedence over an injected telemetry default for the same variable, and `forgectl launch which` MUST name the injected variables without showing their values.

#### Scenario: Profile sets the endpoint
- **WHEN** telemetry is on and the launch profile sets `OTEL_EXPORTER_OTLP_ENDPOINT`
- **THEN** the launched session uses the profile's value
