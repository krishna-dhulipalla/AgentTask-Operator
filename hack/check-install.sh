#!/usr/bin/env bash
# Use a fresh, disposable Kind cluster and do not touch the caller's kubeconfig.
set -euo pipefail
cd "$(dirname "$0")/.."
version=$(cat VERSION)
image="ghcr.io/krishna-dhulipalla/agenttask-operator:v$version"
format=${1:?choose helm or yaml}
[[ "$format" == helm || "$format" == yaml ]] || exit 2
cluster="agenttask-$format-$$"
work=$(mktemp -d)
export KUBECONFIG="$work/kubeconfig"
cleanup() {
  if [[ $? -ne 0 ]]; then
    kubectl get pods -A || true
    kubectl get events -A --sort-by=.lastTimestamp | tail -40 || true
    kubectl get agenttasks -A -o yaml || true
  fi
  kind delete cluster --name "$cluster"
  rm -rf "$work"
}
trap cleanup EXIT
kind create cluster --name "$cluster" --image kindest/node:v1.34.0 --wait 120s
kind load docker-image "$image" --name "$cluster"
kubectl apply -f https://github.com/cert-manager/cert-manager/releases/download/v1.19.2/cert-manager.yaml
kubectl -n cert-manager wait --for=condition=Available deployment --all --timeout=150s

if [[ "$format" == helm ]]; then
  ns=agenttask-helm-test
  helm install agenttask "dist/agenttask-$version.tgz" --namespace "$ns" --create-namespace --wait --timeout 3m
else
  ns=agenttask-operator-system
  kubectl apply -f dist/install.yaml
fi
kubectl -n "$ns" rollout status deployment/agenttask-operator-controller-manager --timeout=180s
kubectl -n "$ns" wait --for=condition=Ready certificate/agenttask-operator-serving-cert --timeout=120s
kubectl wait --for='jsonpath={.webhooks[0].clientConfig.caBundle}' \
  validatingwebhookconfiguration/agenttask-operator-validating-webhook-configuration --timeout=90s
kubectl create namespace tasks
example=config/samples/execution_v1alpha1_agenttask.yaml
# Wait for admission to handle a request before submitting the example.
for attempt in {1..30}; do
  if kubectl -n tasks create --dry-run=server -f "$example"; then break; fi
  sleep 2
done
kubectl -n tasks create -f "$example"
kubectl -n tasks wait --for=jsonpath='{.status.phase}'=Succeeded agenttask/agenttask-sample --timeout=120s
out=$(kubectl -n tasks get agenttask agenttask-sample -o jsonpath='{.status.result.json}')
[[ "$out" == '{"message": "hello"}' ]]
kubectl -n tasks delete -f "$example" --timeout=60s
if [[ "$format" == helm ]]; then
  helm uninstall agenttask -n "$ns" --wait
  kubectl get crd agenttasks.execution.agenttask.io
else
  kubectl delete -f dist/install.yaml --timeout=120s
fi
