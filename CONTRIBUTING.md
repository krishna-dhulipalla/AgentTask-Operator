# Contributing

Start with the [development setup](docs/setup_guide.md). Keep changes focused and add a test for behavior changes. Use a dedicated Kind cluster for end-to-end tests. Never use a shared cluster for teardown tests.

Run `make lint` and `make test`. After changing API types or markers, regenerate the derived objects with `make manifests generate`. When deployment resources change, run `make distribution` with Helm 3 available and commit the updated `dist/install.yaml`. The chart archive is built from the same resources. Do not commit binaries or archives.

## Releasing

1. In a release PR, update `VERSION` to a new numeric major.minor.patch version. Update the examples and run `make distribution`. Verify the rendered installer pins the intended image.
2. Review lint, tests, isolated end-to-end tests, the two installation jobs and the six CLI builds. Merge only after all checks pass.
3. A change to `VERSION` on main triggers the distribution workflow. It rebuilds and tests the packages, pushes the multi-platform image to GHCR, then creates the matching tag and GitHub release with SHA-256 checksums. Pull requests have read-only distribution permissions.
4. Verify that anonymous clients can pull the controller image. On first publication set the new package's visibility to public. Check the release downloads and run the README example. For a failed run, inspect the logs and published artifacts before rerunning. Never replace an existing release tag.

Report security concerns through [SECURITY.md](SECURITY.md).
