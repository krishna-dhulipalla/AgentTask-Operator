# AgentTask Operator

AgentTask gives a team a common way to run short, reviewed Python scripts on an existing Kubernetes cluster. Instead of managing worker Pods directly, a caller submits an AgentTask, waits for completion and reads its small JSON result.

The first self-hosted release includes a Pod backend, validation webhook, deadlines, cancellation, optional task expiration, metrics, a CLI, a YAML installer and a Helm chart.

A hardened runtime for untrusted code, durable artifact storage, enforced multi-tenancy and a managed API are outside this release. See the [security model](../SECURITY.md), [lifecycle](architecture.md) and [quickstart](../README.md).
