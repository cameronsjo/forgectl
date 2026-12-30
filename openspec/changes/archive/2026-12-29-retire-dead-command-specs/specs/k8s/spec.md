## REMOVED Requirements

### Requirement: logs forwards kubectl arguments verbatim
**Reason**: The `forgectl k8s` command group is retired.
**Migration**: Run `kubectl logs` directly.

### Requirement: Severity floor filters only recognized JSON
**Reason**: The `forgectl k8s` command group is retired.
**Migration**: None.

### Requirement: Untrusted output is rendered inert
**Reason**: The `forgectl k8s` command group is retired.
**Migration**: None.

### Requirement: Color policy
**Reason**: The `forgectl k8s` command group is retired.
**Migration**: None.

### Requirement: kubectl exit status propagates
**Reason**: The `forgectl k8s` command group is retired.
**Migration**: None.

### Requirement: ns reads or switches the namespace
**Reason**: The `forgectl k8s` command group is retired.
**Migration**: Run `kubectl config set-context --current --namespace=<name>` directly.

### Requirement: exec hands kubectl the terminal
**Reason**: The `forgectl k8s` command group is retired.
**Migration**: Run `kubectl exec` directly.

### Requirement: inspect validates the workload reference
**Reason**: The `forgectl k8s` command group is retired.
**Migration**: Run `kubectl describe` and `kubectl get` directly.

### Requirement: inspect runs a fixed describe, get, events sequence
**Reason**: The `forgectl k8s` command group is retired.
**Migration**: Run `kubectl describe`, `kubectl get -o wide`, and `kubectl get events` directly.
