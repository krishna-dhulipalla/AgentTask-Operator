#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
os=${1:?specify the target operating system}
arch=${2:?specify the target architecture}
version="v$(cat VERSION)"
mkdir -p out
path="out/agentctl-$os-$arch"
if [[ "$os" == windows ]]; then path="$path.exe"; fi
CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -mod=readonly -trimpath \
  -ldflags "-s -w -X agenttask.io/operator/cmd/agentctl/cmd.version=$version" -o "$path" ./cmd/agentctl
if [[ "$os/$arch" == "$(go env GOOS)/$(go env GOARCH)" ]]; then
  "$path" --version | grep -Fx "agentctl version $version"
fi
