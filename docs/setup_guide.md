# Local development

Use Go 1.25.3 or newer, Make, Docker with BuildKit, kubectl and Kind. Helm 3 is needed to package and test the release. For a prebuilt installation follow the [quickstart](../README.md).

## Test the source

```sh
go mod download
make lint
make test
make test-e2e
```

The unit and integration suites use local envtest binaries. The end-to-end suite creates and deletes a Kind cluster named `agenttask-operator-test-e2e`. Ensure that name is unused.

## Build and test the packages

```sh
make distribution
bash hack/build-cli.sh linux amd64
docker build -t "ghcr.io/krishna-dhulipalla/agenttask-operator:v$(cat VERSION)" .
bash hack/check-install.sh yaml
bash hack/check-install.sh helm
```

The installer and chart appear under `dist/`. The CLI binary appears under `out/`. Each install test uses a new Kind cluster, a temporary kubeconfig and the local image. It provisions cert-manager, runs the example, checks the JSON result, uninstalls the controller and deletes the cluster.

For interactive development create a separate Kind cluster with a unique name. Install cert-manager as described in the quickstart. Build a development image with `make docker-build IMG=agenttask:dev`, load it with `kind load docker-image agenttask:dev --name YOUR_CLUSTER` and run `make deploy IMG=agenttask:dev` with that cluster selected. This last command updates the local Kustomize image setting. Keep that development override out of your PR.
