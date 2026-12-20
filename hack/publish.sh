#!/usr/bin/env bash
# Called only by the publish job for a checked commit on main.
set -euo pipefail
cd "$(dirname "$0")/.."
version=$(cat VERSION)
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 1
tag="v$version"
image="ghcr.io/${GITHUB_REPOSITORY,,}:$tag"
grep -qF "image: $image" dist/install.yaml
if gh release view "$tag" >/dev/null 2>&1; then
  echo "Release $tag already exists. Bump VERSION for a new release." >&2
  exit 1
fi
if git ls-remote --exit-code --tags origin "refs/tags/$tag" >/dev/null; then
  echo "Tag $tag already exists." >&2
  exit 1
fi

test -s "out/agenttask-$version.tgz"
for arch in amd64 arm64; do
  for target in "linux-$arch" "darwin-$arch" "windows-$arch.exe"; do
    test -s "out/agentctl-$target"
  done
done
cp dist/install.yaml out/
cp config/samples/execution_v1alpha1_agenttask.yaml out/example.yaml
cp config/crd/bases/execution.agenttask.io_agenttasks.yaml out/agenttasks-crd.yaml
cp LICENSE out/
(cd out && sha256sum -- * > SHA256SUMS)
printf '%s' "$GH_TOKEN" | docker login ghcr.io -u "$GITHUB_ACTOR" --password-stdin
docker buildx create --use --driver docker-container
docker buildx build --platform linux/amd64,linux/arm64 \
  --label "org.opencontainers.image.source=$GITHUB_SERVER_URL/$GITHUB_REPOSITORY" \
  --label "org.opencontainers.image.revision=$GITHUB_SHA" \
  --label "org.opencontainers.image.version=$tag" \
  --label "org.opencontainers.image.licenses=Apache-2.0" \
  -t "$image" --push .
docker buildx imagetools inspect "$image"
gh release create "$tag" out/* --target "$GITHUB_SHA" --title "AgentTask Operator $tag" \
  --notes "Install on your own Kubernetes cluster with cert-manager. Choose install.yaml or agenttask-$version.tgz. The controller image is \`$image\` for Linux amd64 and arm64. Use only with trusted Python code. See the [quickstart]($GITHUB_SERVER_URL/$GITHUB_REPOSITORY/blob/$tag/README.md) and verify downloads with SHA256SUMS."
