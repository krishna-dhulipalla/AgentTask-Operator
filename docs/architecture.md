# AgentTask lifecycle

1. The CLI or kubectl creates a namespaced `execution.agenttask.io/v1alpha1` AgentTask. Admission checks the runtime, deadline, code source and active task count. Supported profiles are `python3.10` and `python3.11`.
2. The controller records a start time and creates a ConfigMap for inline source or uses the selected key of an existing ConfigMap. For the Pod backend it creates a deny-ingress and deny-egress NetworkPolicy and a non-root Pod. NetworkPolicy enforcement depends on the cluster.
3. The worker executes `/workspace/entrypoint.py`. The task may write a JSON document to `/workspace/artifacts/result.json`. The controller copies the container termination message to `status.result.json` on success. Keep the result below 4 KiB to avoid truncation. Standard output is available through Pod logs while the Pod exists.
4. The controller records a terminal outcome before cleaning up its worker. Outcomes are `Succeeded`, `Failed`, `Canceled` or `Timeout`. Cancellation is requested by setting `spec.canceled` to true. A finalizer handles worker cleanup on task deletion.
5. An optional `ttlSecondsAfterFinished` controls task record retention. Zero schedules immediate deletion, and omission keeps the record until manually deleted.

Use `backend: pod` for the supported path. Automatic selection considers the optional Sandbox CRD if installed. The experimental Sandbox adapter only submits a resource and reads its phase. The repository's mock CRD does not run Python and is excluded from both release installers.
