# Security policy

Use v0.1.x with trusted task authors and reviewed Python. The operator has cluster-wide permissions to manage Pods, ConfigMaps, network policies and task resources. Treat permission to create AgentTasks as permission to run code in that namespace.

## Before you install

- Use a dedicated workload namespace and restrict access to its task objects, Pod logs, ConfigMaps and status. Keep sensitive workloads and credentials elsewhere. A task can select a ConfigMap key from its namespace. Only administrators should edit the runtime profile ConfigMap.
- Use a LimitRange for default CPU and memory bounds, ResourceQuota for aggregate usage and a network plugin that enforces NetworkPolicy. Verify effective traffic restrictions in your cluster. Kubernetes policies are additive. The webhook's active-task check is best effort.
- The Pod backend runs as a non-root user with a read-only root filesystem, dropped capabilities, runtime-default seccomp and no mounted service account token. Pods share the host kernel. The tenant label is informational. Neither it nor the mock Sandbox backend provides tenant isolation.
- Avoid secrets in code, labels, stdout and results. Inline source is stored in the task and a ConfigMap. Configure record retention with a TTL.

## Reporting a vulnerability

Use the repository's Security tab to report a vulnerability privately if private reporting is available. Otherwise contact the maintainer privately through the contact details on their GitHub profile. Include the release, cluster version, expected behavior and a minimal reproduction. Keep credentials, private task data and sensitive reproduction details out of public issues.
