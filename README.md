---
title: Operator
description: The Kubernetes operator that deploys and manages a control plane (Controller, Router, NATS) from a ControlPlane custom resource. Install and docs.
audience: operator
---

# Operator

[![CI](https://github.com/eclipse-iofog/iofog-operator/actions/workflows/ci.yml/badge.svg?branch=develop)](https://github.com/eclipse-iofog/iofog-operator/actions/workflows/ci.yml)
[![Release](https://github.com/eclipse-iofog/iofog-operator/actions/workflows/release.yml/badge.svg)](https://github.com/eclipse-iofog/iofog-operator/actions/workflows/release.yml)
[![Go](https://img.shields.io/badge/Go-1.27.5-blue.svg)](https://go.dev/)
[![License](https://img.shields.io/badge/License-EPL--2.0-blue.svg)](https://github.com/eclipse-iofog/iofog-operator/blob/develop/LICENSE)
[![govulncheck](https://github.com/eclipse-iofog/iofog-operator/actions/workflows/govulncheck.yml/badge.svg)](https://github.com/eclipse-iofog/iofog-operator/actions/workflows/govulncheck.yml)

<!-- docs-lint-disable-file N1: this repo builds two flavours from one tree; the registry, CRD API group and Helm index come from the flavour (CI variables), so the mirror tables name both. -->

The operator is a Kubernetes controller for Eclipse ioFog control planes. It watches `ControlPlane` custom resources and deploys the Controller, the Router, NATS and the cluster resources they need. It does not deploy applications. Create those with the CLI, the Controller REST API or the Go SDK once the control plane is ready.

**Upstream:** [eclipse-iofog/iofog-operator](https://github.com/eclipse-iofog/iofog-operator). **Mirror:** [Datasance/iofog-operator](https://github.com/Datasance/iofog-operator).

## Mirrors and flavours

Both mirrors build from the same git tree. CI variables select the container registry, the CRD API group, the Helm index and the default ControlPlane name.

| Mirror | Operator image | OLM bundle image | CRD API group | Helm repository |
| --- | --- | --- | --- | --- |
| Eclipse ioFog (upstream) | `ghcr.io/eclipse-iofog/operator` | `ghcr.io/eclipse-iofog/operator-bundle` | `iofog.org/v3` | `https://eclipse-iofog.github.io/iofog-operator` |
| Datasance | `ghcr.io/datasance/operator` | `ghcr.io/datasance/operator-bundle` | `datasance.com/v3` | `https://datasance.github.io/iofog-operator` |

`kind: ControlPlane` and every `spec` field are the same in both. Replace the API group in the examples if you use the other mirror.

Release tags are `v<version>`. Image tags use the version without the `v`. A `v*` tag on each mirror runs `release.yml`, which publishes the images, the manifest tarballs, the OLM bundle and the Helm chart. Branch builds never push images.

## Prerequisites

| Tool | Version |
| --- | --- |
| Kubernetes | 1.22 or later <!-- TODO(verify): the OLM bundle sets minKubeVersion 1.18.0 (bundle/manifests/iofog-operator.clusterserviceversion.yaml). Confirm the supported minimum and align both. --> |
| Helm | 3.x, for the Helm install |
| Go | The version in `go.mod`, to build from source |

> **Note:** v3.8.0 was a greenfield release. There is no in-place upgrade from v3.7 or earlier. Uninstall the old operator and its CRDs first. The v3.8 operator manages only `ControlPlane` resources; the Application CRD and the old auth fields were removed in v3.8.0.

## Install

### Helm (recommended)

Each mirror publishes the chart to its own Helm repository (see the table above). The chart installs the operator, the CRD and one ControlPlane. Values, validation and upgrade notes are in the [Helm chart README](charts/iofog-operator/README.md).

```bash
helm repo add iofog-operator https://eclipse-iofog.github.io/iofog-operator
helm repo update
helm install iofog-operator iofog-operator/iofog-operator \
  --namespace iofog-system --create-namespace \
  --version {{OPERATOR_CHART_VERSION}} \
  --set auth.bootstrap.password='ReplaceMe1!x'
```

### Manifest tarballs

Each GitHub release has two tarballs, one per flavour: `manifests-iofog-<version>.tar.gz` and `manifests-datasance-<version>.tar.gz`.

```bash
VERSION={{OPERATOR_CHART_VERSION}}
FLAVOR=iofog   # or datasance

curl -fsSL -o manifests.tar.gz \
  "https://github.com/eclipse-iofog/iofog-operator/releases/download/v${VERSION}/manifests-${FLAVOR}-${VERSION}.tar.gz"
tar xzf manifests.tar.gz
kubectl apply -f "manifests-${FLAVOR}-${VERSION}/crds/"
kubectl apply -f "manifests-${FLAVOR}-${VERSION}/operator/install.yaml"
```

`install.yaml` installs the operator with its ServiceAccount and Role into the current namespace. The operator handles only the ControlPlanes in that namespace.

Then edit `manifests-*/samples/controlplane.yaml` for your cluster and apply it.

### OLM

The OLM bundle is a container image, `operator-bundle:<version>`. The package is `iofog-operator` and the channel is `stable`. The cluster needs the Operator Lifecycle Manager.

```bash
VERSION={{OPERATOR_CHART_VERSION}}
REGISTRY=ghcr.io/eclipse-iofog   # or ghcr.io/datasance

operator-sdk run bundle "${REGISTRY}/operator-bundle:${VERSION}" \
  --namespace iofog-system --timeout 5m
```

For a catalog-based install, add the bundle image to a catalog source in your registry.

## Documentation

| Page | What it covers |
| --- | --- |
| [How the operator works](docs/controlplane/how-it-works.md) | The operator process, the status conditions and the Controller reconcile path: Deployment, Secrets, login, router and NATS hub registration |
| [ControlPlane CRD reference](docs/controlplane/controlplane-crd.md) | Every `spec` and `status` field, operator defaults, the Kubernetes objects created and the CR field to environment variable mapping |
| [Router and NATS](docs/controlplane/router-and-nats.md) | How the operator builds the Router Deployment and the NATS StatefulSet, their certificates and configuration files, and how it registers them with the Controller |
| [Securing the cluster](docs/controlplane/securing-cluster.md) | Controller HTTPS (pod TLS Secret or Ingress), Router and NATS certificates, bring-your-own CA, CA import into the Controller and cert-manager examples |
| [Helm chart](charts/iofog-operator/README.md) | Chart values, validation rules, install, upgrade and uninstall |

Sample ControlPlane manifests:

- [`config/cr/controlplane.yaml`](config/cr/controlplane.yaml): annotated sample
- [`config/cr/local/controlplane.yaml`](config/cr/local/controlplane.yaml): local development
- [`apis/controlplanes/v3/testdata/controlplane-ref.yaml`](apis/controlplanes/v3/testdata/controlplane-ref.yaml): the reference used in tests

## Contributing

Work on the `develop` branch of the mirror (feature branches `operator/<plan>-<topic>`) and open a pull request to `eclipse-iofog/iofog-operator` `develop`. After the merge, the same `v*` tag goes on both mirrors. [CONTRIBUTING](CONTRIBUTING) lists the CI repository variables.

```bash
make quality    # lint, gosec and govulncheck
make build      # Eclipse ioFog; for Datasance add OPERATOR_CRD_GROUP=datasance.com
make test
make run        # off-cluster; uses KUBECONFIG and WATCH_NAMESPACE
```

For the local end-to-end checks of the reconcile path on OrbStack or k3s, see [hack/local/README.md](hack/local/README.md) (`make local-e2e-setup`, `make run`, `make local-scenarios`). `make help` lists every target, including manifest generation, the bundle and the release tarballs.

## License

Eclipse Public License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
