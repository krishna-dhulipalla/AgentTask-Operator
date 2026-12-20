# AgentTask Operator

Run short, trusted Python jobs on your Kubernetes cluster. Submit an `AgentTask` with a script, timeout and resource limits. The controller creates a worker Pod, records its outcome and small JSON result, then cleans up the worker. Your code stays on infrastructure you operate.

[Release downloads](https://github.com/krishna-dhulipalla/AgentTask-Operator/releases/tag/v0.1.0) · [How it works](docs/architecture.md) · [Security model](SECURITY.md) · [Development](docs/setup_guide.md)

**v0.1.0 is for trusted workloads.** The Pod backend shares the node kernel. Keep unreviewed AI output and arbitrary public submissions out of this cluster. The optional Sandbox integration is a mock. This project does not supply a hosted execution service.

## Install

Use a test cluster first. You need cluster administrator access to install the CRD, cluster roles and admission webhook. Install once per cluster, using **one** of the methods below. The Linux controller image supports amd64 and arm64. A network plugin that enforces NetworkPolicy is required for traffic restrictions.

Both methods require a working [cert-manager](https://cert-manager.io/docs/installation/). Skip this step if your cluster already runs it. These commands match the disposable cluster test.

```sh
kubectl apply -f https://github.com/cert-manager/cert-manager/releases/download/v1.19.2/cert-manager.yaml
kubectl -n cert-manager wait --for=condition=Available deployment --all --timeout=150s
```

### Option A · kubectl

```sh
kubectl apply -f https://github.com/krishna-dhulipalla/AgentTask-Operator/releases/download/v0.1.0/install.yaml
```

### Option B · Helm 3

```sh
helm install agenttask https://github.com/krishna-dhulipalla/AgentTask-Operator/releases/download/v0.1.0/agenttask-0.1.0.tgz \
  --namespace agenttask-operator-system --create-namespace --wait --timeout 3m
```

You can override `image.repository`, `image.tag` and `replicaCount` with Helm. The default image is `ghcr.io/krishna-dhulipalla/agenttask-operator:v0.1.0`.

## Run your first task

Wait for the controller and webhook. If you chose a different Helm namespace, substitute it below.

```sh
kubectl -n agenttask-operator-system rollout status deployment/agenttask-operator-controller-manager --timeout=180s
kubectl -n agenttask-operator-system wait --for=condition=Ready certificate/agenttask-operator-serving-cert --timeout=120s
kubectl wait --for='jsonpath={.webhooks[0].clientConfig.caBundle}' \
  validatingwebhookconfiguration/agenttask-operator-validating-webhook-configuration --timeout=90s
```

Submit the [example](config/samples/execution_v1alpha1_agenttask.yaml) in a dedicated namespace. It uses Python 3.11, a 60-second deadline, a quarter of a CPU and 128 MiB of memory at most.

```sh
kubectl create namespace tasks
kubectl -n tasks create -f https://github.com/krishna-dhulipalla/AgentTask-Operator/releases/download/v0.1.0/example.yaml
kubectl -n tasks wait --for=jsonpath='{.status.phase}'=Succeeded agenttask/agenttask-sample --timeout=120s
kubectl -n tasks get agenttask agenttask-sample -o jsonpath='{.status.result.json}{"\\n"}'
```

Expected output is `{"message": "hello"}`. The sample keeps the task record for 10 minutes. If it fails, inspect `kubectl -n tasks get agenttask agenttask-sample -o yaml` for the phase, reason and message.

## Optional CLI

Download `agentctl` for Linux, macOS (darwin) or Windows on amd64 or arm64. The CLI uses your Kubernetes context. On Linux amd64, run the following in an empty download directory.

```sh
base=https://github.com/krishna-dhulipalla/AgentTask-Operator/releases/download/v0.1.0
curl -fLO "$base/agentctl-linux-amd64"
curl -fLO "$base/SHA256SUMS"
grep '  agentctl-linux-amd64$' SHA256SUMS | sha256sum -c - && chmod +x agentctl-linux-amd64
./agentctl-linux-amd64 --version
./agentctl-linux-amd64 list -n tasks
./agentctl-linux-amd64 describe agenttask-sample -n tasks
```

For your own script, write a small result to `/workspace/artifacts/result.json`. Printing only writes to Pod logs, which can disappear as soon as the worker finishes.

```python
# hello.py
import json
with open("/workspace/artifacts/result.json", "w") as result:
    json.dump({"sum": sum(range(100))}, result)
```

```sh
./agentctl-linux-amd64 run hello.py -n tasks --profile python3.11 --backend pod --timeout 60
```

Use the returned task name with `get`, `describe`, `logs` or `delete`. The CLI omits resource limits and automatic task deletion. Set a namespace LimitRange and ResourceQuota, or submit YAML with explicit resource limits and `ttlSecondsAfterFinished`. Delete CLI task records when you finish.

## Upgrading and uninstalling

Keep the controller running while deleting tasks so it can process finalizers. Back up results first. Check `kubectl get agenttasks -A` and remove only the tasks you intend to delete.

- **Helm** — Apply the new release's `agenttasks-crd.yaml` before upgrading the chart. To uninstall, run `helm uninstall agenttask -n agenttask-operator-system`. Helm retains the CRD.
- **YAML** — Apply the next version's installer to upgrade. For a full teardown on a disposable cluster, delete the same installer with `kubectl delete -f`. This removes the CRD, all remaining task records cluster-wide and the operator namespace with its contents. Check for shared resources first.

Leave shared cert-manager installations in place. See [CONTRIBUTING.md](CONTRIBUTING.md) for release checks and [LICENSE](LICENSE) for Apache 2.0 terms.
