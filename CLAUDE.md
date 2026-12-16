# ioFog Operator

The Kubernetes operator that deploys and manages an Eclipse ioFog or Datasance PoT control plane (Controller, router, NATS) through a `ControlPlane` custom resource. The module path is `github.com/eclipse-iofog/iofog-operator/v3`. Both mirrors share the code; CI variables select the CRD API group, registry, Helm index and labels.

## Layout

```
main.go                     operator entry point
apis/controlplanes/         ControlPlane API types
controllers/controlplanes/  reconciler
internal/                   auth, util
config/                     kustomize: CRDs (one set per flavour), RBAC, manager, samples, local CRs
charts/iofog-operator/      Helm chart
bundle/                     OLM bundle
docs/                       control plane and Helm docs
hack/local/                 local end-to-end scripts (OrbStack or k3s)
```

## Build and test

- Go version: the one in `go.mod`.
- Unit tests: `go test ./... -count=1`.
- Quality: `make quality` (lint, gosec, govulncheck).
- Generated code and CRDs: `make manifests` for both flavours; `make gen-check` must pass.
- Local end-to-end: `make local-e2e-setup`, then `make run` and `make local-scenarios`. See `hack/local/README.md`.

## Rules

- Branch from `develop` (feature branches `operator/<plan>-<topic>`); pull requests target `develop`.
- After changing `go.mod` or `go.sum`, run `make sbom` and commit the four SBOM files; CI runs `make sbom-check`.
- API type changes need regenerated deepcopy and CRDs for both flavours, committed together. CI fails on drift.
- Changes to reconcile behaviour need a scenario in `hack/local` or a unit test for the failure path.
- Keep the Helm chart, OLM bundle and kustomize config consistent when defaults change.
- Don't reintroduce per-file copyright headers, removed ControlPlane auth schema fields, the Application CRD or its reconciler, Azure Pipelines CI, or image pushes on branch builds.
- User-facing changes get a `CHANGELOG.md` entry under `[Unreleased]`.

## Security

Report vulnerabilities through the Eclipse Foundation process. Never commit kubeconfigs, passwords, database credentials or certificates.
