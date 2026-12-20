#!/usr/bin/env bash
# Build both installation formats from the same Kustomize resources.
set -euo pipefail
cd "$(dirname "$0")/.."
version=$(cat VERSION)
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo 'Invalid VERSION' >&2; exit 1; }
repo=ghcr.io/krishna-dhulipalla/agenttask-operator
image="$repo:v$version"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cp -R config "$tmp/"
(cd "$tmp/config/manager" && "${KUSTOMIZE:-kustomize}" edit set image "controller=$image")
"${KUSTOMIZE:-kustomize}" build "$tmp/config/default" > "$tmp/install.yaml"
grep -qF "image: $image" "$tmp/install.yaml"

# Helm manages the release namespace and installs CRDs before templates.
# Keep cluster-scoped resource names stable. Install once per cluster.
chart="$tmp/chart"
mkdir -p "$chart"/{templates,crds} dist
cp packaging/values.yaml LICENSE "$chart/"
cp packaging/NOTES.txt "$chart/templates/"
sed -e "s/^version: .*/version: $version/" -e "s/^appVersion: .*/appVersion: v$version/" \
  packaging/Chart.yaml > "$chart/Chart.yaml"
awk -v chart="$chart" '
  function flush() {
    if (!doc || kind == "Namespace") return
    if (kind == "CustomResourceDefinition") print doc > (chart "/crds/agenttasks.yaml")
    else print "---\n" doc > (chart "/templates/operator.yaml")
  }
  /^---$/ { flush(); doc = ""; kind = ""; next }
  /^kind: / { kind = $2 }
  { doc = doc $0 "\n" }
  END { flush() }
' "$tmp/install.yaml"

sed -i.bak \
  -e 's/agenttask-operator-system/{{ .Release.Namespace }}/g' \
  -e 's|app.kubernetes.io/managed-by: kustomize|app.kubernetes.io/managed-by: {{ .Release.Service }}|' \
  -e 's/^  replicas: 1$/  replicas: {{ .Values.replicaCount }}/' \
  -e 's/^        image: .*/        image: {{ printf "%s:%s" .Values.image.repository (default .Chart.AppVersion .Values.image.tag) | quote }}/' \
  "$chart/templates/operator.yaml"
rm "$chart/templates/operator.yaml.bak"
helm lint "$chart" --strict
helm template agenttask "$chart" --include-crds -n smoke-test > "$tmp/rendered"
grep -qF "image: \"$image\"" "$tmp/rendered"
grep -qF 'agenttask-operator-webhook-service.smoke-test.svc' "$tmp/rendered"
grep -qF 'inject-ca-from: smoke-test/agenttask-operator-serving-cert' "$tmp/rendered"
grep -qF 'name: agenttasks.execution.agenttask.io' "$tmp/rendered"
if grep -Eq 'agenttask-operator-system|SERVICE_NAME|SERVICE_NAMESPACE|kind: Namespace$' "$tmp/rendered"; then
  echo 'Chart contains a fixed namespace or placeholder' >&2
  exit 1
fi
helm package "$chart" --destination dist
cp "$tmp/install.yaml" dist/install.yaml
