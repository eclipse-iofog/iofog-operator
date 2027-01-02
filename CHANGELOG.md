# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- **Release SBOMs and signatures** - the operator image gets a BuildKit SBOM and SLSA provenance attestation. The operator and bundle images are signed with keyless cosign. The GitHub release attaches `iofog-operator-<version>.cdx.json`, `iofog-operator-<version>.spdx.json` and `LICENSE-3RD-PARTY.md` from license-gen. Verify an image with `cosign verify <image>@<digest> --certificate-identity-regexp '^https://github.com/<owner>/iofog-operator/' --certificate-oidc-issuer https://token.actions.githubusercontent.com`.

### Changed

- **Operator upgrades update the control plane (action needed)** - after an operator upgrade, the operator does one full update of every ControlPlane, also when nobody changes the ControlPlane. Pods whose settings changed restart, NATS pods one at a time. Image tags set in `spec.images` stay. Components without one move to the default of the new operator. When you upgrade to this release, change the operator and the image tags together: the hub now requires TLS on 4222, and an older Controller or NATS image can't connect to it. The operator records its work in the annotation `<domain>/reconciled-by` on the ControlPlane. An unchanged ControlPlane is not updated again. The update overwrites manual changes to objects that the operator manages. If you scaled the `nats` StatefulSet by hand, set `spec.replicas.nats` to that number before the upgrade. Otherwise the operator scales it down and deletes the PVCs of the removed pods. Run only one operator for a namespace: two different builds would update the same ControlPlane in turns.
- **TLS on the NATS client port (action needed)** - the hub requires TLS on **4222**, with the `nats-mqtt-server` certificate signed by `default-nats-local-ca`. Clients that connect without TLS are refused. The port is now on the `nats` Service. The operator deletes the `nats-server` Service on upgrade. Clients in the cluster must change `nats://nats-server.<namespace>...:4222` to `tls://nats.<namespace>.svc.cluster.local:4222` and trust the `ca.crt` of that Secret. The monitor port **8222** is only on `nats-headless`. If you created `nats-mqtt-server` yourself, add `127.0.0.1` and `nats.<namespace>.svc.cluster.local` to its names before you upgrade. Without `127.0.0.1` the NATS wrapper can't connect to its own server.
- **`nats` Service exposes 4222** - with the default type LoadBalancer, the client port is reachable from outside the cluster. TLS and NATS credentials protect it. Restrict it with your firewall or load balancer settings if you don't need it.
- **NATS scaling without restarts** - hub cluster routes use full pod names (`nats-N.nats-headless.<namespace>.svc.cluster.local`), which the certificate covers with a wildcard. A replica change no longer replaces certificates, and a scale-down no longer restarts the remaining pods. The Kubernetes cluster domain must be `cluster.local`. The NATS StatefulSet rolls once after the upgrade. Use the Controller and NATS images of this release or later. Route TLS errors in the hub logs are expected until every pod has restarted.
- **NATS scale-down removes data (action needed)** - when `spec.replicas.nats` goes down, the operator now stops one pod at a time, removes the server from the JetStream cluster and deletes its PVC. JetStream then counts its majority from the servers that still exist. Streams with 1 replica on a removed pod are lost, so move them or raise their replica count first. PVCs left behind by an earlier scale-down are deleted too, right after the operator upgrade. This needs a Controller with `POST /api/v3/nats/hub/peers/remove`.
- **Controller Role** - a new Role no longer has `update` and `patch` on the `nats` StatefulSet. The operator does not change a Role that exists.
- **NATS account deletion** - the hub resolver now has `allow_delete: true` (no `hard_delete`), so the hub accepts operator-signed account delete requests and keeps a tombstone that stops a deleted account from coming back. The value comes from the new container env `NATS_RESOLVER_ALLOW_DELETE`, because nats-server can't reload this setting and all hub pods share one ConfigMap. Upgrading the operator rolls the NATS StatefulSet once, one pod at a time. During the rollout, hub pods not yet replaced log that `server.conf` is invalid and keep running with their loaded config.
- **Component images** - the default images are controller **3.9.7-rc.8**, router **3.9.7-rc.4** and NATS **2.15.4-1-rc.1**. The Go SDK is **v3.9.7-rc.2**.
- **Base images** - the runtime image moves from UBI 9 minimal **9.8**, which gets no more updates, to the current **9.9**. The digest pin of the builder `golang:1.27.5-alpine3.25` is refreshed.
- **Pre-releases** - a pre-release, such as `v3.9.5-rc.1`, no longer moves the `latest` image tag, and no longer replaces `values.yaml`, `marketplace-values.yaml` and the landing page of the Helm repository. Its chart is still in the Helm repository; install it with `--version`.
- **Database TLS (action needed)** - the Controller of this release applies `spec.database.ssl` and `spec.database.ca`, which the Controller 3.9.6 ignored. Before you upgrade with `ssl: true`, check that the database server offers TLS and that its certificate is from the CA in `ca`, if you set one. For PostgreSQL with a CA, the certificate must also contain the DNS name or IP address in `spec.database.host`. Otherwise the Controller does not start.

### Deprecated

- **`spec.services.natsServer`** - accepted and ignored. The Helm value `services.natsServer` is ignored too.

### Fixed

- **Eclipse ioFog flavour (action needed)** - the Eclipse ioFog operator now handles `iofog.org/v3` ControlPlanes. Before, every build only handled `datasance.com/v3`, so it ignored them. It no longer handles `datasance.com/v3` ControlPlanes: use the Datasance operator image for those. `make build` and the `Dockerfile` set the CRD group from `OPERATOR_CRD_GROUP` (default `iofog.org`). The Datasance flavour is unchanged.
- **Manifest tarballs and OLM bundle** - the RBAC rules now name the CRD group of the flavour. Each manifest tarball now uses the operator image of its own flavour. Before, both tarballs of a release used the image of the mirror that published them.
- **NATS certificates** - `nats-site-server` and `nats-mqtt-server` are now reissued when the LoadBalancer or ingress address changes. A new LoadBalancer address no longer needs a ControlPlane change. The operator updates the Secrets in place. Before, it deleted and recreated them, so a failed create left hub pods unable to start. Server certificates that you created yourself are no longer replaced.
- **Route TLS errors after a hub restart** - hub pods no longer connect to each other by pod IP, which the certificate does not cover. When an edge node with a NATS server was connected, a restart of hub pods could start TLS errors in the hub logs that did not stop, and use CPU time. Each hub pod now advertises its full name through the new container env `NATS_CLUSTER_ADVERTISE`. The errors stop when every hub pod has restarted once, which the upgrade does.
- **Operator upgrade** - a new operator now brings a ready ControlPlane up to date by itself. Before, its new settings were not applied until the next ControlPlane change. If the old operator still handled that change, they were missing until a later one.
- **NATS upgrade with a broken pod** - an upgrade no longer stops when a hub pod is already down. A pod with the old settings can crash on the new `server.conf`, and the StatefulSet waits for it before it replaces any pod. The operator now deletes such a pod, so that it starts with the new settings. It does this only when the pod has an old revision, isn't ready, and its container crash-loops or can't start. It deletes one pod at a time and keeps the PVC. The ControlPlane now stays **updating** until every hub pod has the new revision.
- **Controller and Router restarts** - an update no longer restarts these pods only because `kubectl rollout restart` was used on them before.
- **Second ControlPlane in a namespace (action needed)** - the operator now refuses a second ControlPlane in the same namespace and sets the condition `conflict` on it. The first one is not changed. Before, the second one took over the NATS hub of the first with another JetStream key, and the hub pods could not start. If a namespace already has more than one ControlPlane, the operator manages the oldest one after the upgrade. Check this with `kubectl get controlplanes -A`. To keep the oldest one, upgrade first, wait until it is `ready`, and then delete the refused ones. If you delete them before the upgrade, Kubernetes can also delete the Controller and the hub of the one you keep. If you use a newer one, move it to its own namespace before you upgrade.
- **NATS data after a ControlPlane is deleted (action needed)** - the operator now keeps the Secret `nats-jetstream-key-<name>` when a ControlPlane is deleted. The NATS PVCs always stayed, but without this key nothing could read them, and with an external database the hub of a recreated ControlPlane could not start. The operator upgrade also protects the key of an existing ControlPlane, so upgrade and wait until it is `ready` before you delete it. The hub of a recreated ControlPlane now starts with all accounts in the Controller database. Before, it knew only the system account until an account changed, so applications could not log in. This needs a Controller of this release. To remove the messages for good, delete the PVCs `js-data-nats-<N>` and the Secret, or the namespace.
- **Manifest tarball and OLM installs** - `install.yaml` now contains the ServiceAccount, Role and RoleBinding of the operator, and the OLM bundle declares its permissions. Before, they were missing, so the operator pod could not start. Helm installs were not affected.
- **CA Secrets** - a Router or NATS CA Secret with a PKCS #8 or EC key works. A CA Secret without a usable key now gives a reconcile error. Before, it ended the operator process.
- `make vulncheck` and `make security-code` now install the pinned govulncheck (v1.11.0) and gosec (v2.30.0) on every run, so both are always built with the Go in use. A copy left over from an older Go could not load Go 1.27 packages. `make lint` reinstalls golangci-lint when the binary is not v2.16.0. `controller-gen` v0.17.3 is installed with the current Go on every run instead of reusing any copy on PATH.
- **Helm chart images** - the packaged chart now uses the Controller and Router versions that the operator is built with. Before, it gave both images the version of the operator. When the versions differed, as in the chart of `v3.9.7-rc.8`, the pods could not start because the images did not exist.
- **Helm chart README** - the install commands in the README of the packaged chart now name the version of the chart. Before, they showed a placeholder.

## [3.9.6] - 2026-12-17

### Added

- **SBOM** - `make sbom` writes `SBOM.md`, `LICENSE-3RD-PARTY.md`, `sbom.cdx.json` (CycloneDX 1.6) and `sbom.spdx.json` (SPDX 2.3) from `sbom.json` with license-gen v1.0.0. CI runs `make sbom-check`, which fails when the files are stale.

### Changed

- **Operator release** - Helm chart `version` / `appVersion`, operator image tag, `VERSION_TAG`, OLM bundle and the Helm deprecation note are **3.9.6**.
- **Default component image tags** - controller and router **3.9.6**; NATS **2.15.4** (Makefile `LDFLAGS`, Helm `values.yaml` / `marketplace-values.yaml`, sample CRs, testdata, OLM bundle CSV, `hack/package-helm.sh`).
- **Builder image** - the `Dockerfile` builder is now `golang:1.27.5-alpine3.25`, pinned by digest. The UBI9 minimal 9.8 runtime digest is already the latest.
- **Quality tooling** - golangci-lint **v2.16.0**, gosec **v2.30.0** and govulncheck **v1.11.0**; the earlier pins do not support Go 1.27.
- **iofog-go-sdk** - bumped to **`github.com/eclipse-iofog/iofog-go-sdk/v3@v3.9.6`**.
- **Docs** - the README, `docs/controlplane/` and the Helm chart README carry front matter and a `docs/docs.yaml` manifest for the docs site. `docs/controlplane/operator.md` is now `how-it-works.md`. Install commands use a version variable instead of a typed version.

### Fixed

- **Docs** - the CRD reference said the DB credentials Secret is created once; the operator updates it on every pass. It also listed default ports for `ingresses.router`; the operator registers those ports as written. All `spec.auth`, `spec.vault` and `ingresses.nats` sub-fields are now listed.

### Security

- **Go 1.27.5** minimum (see `go.mod`). CI, the govulncheck workflow and the release workflow use the same toolchain. Clears the standard library findings [GO-2026-7037](https://pkg.go.dev/vuln/GO-2026-7037), [GO-2026-7039](https://pkg.go.dev/vuln/GO-2026-7039), [GO-2026-7049](https://pkg.go.dev/vuln/GO-2026-7049), [GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051) and [GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052). GO-2026-7051 also affects `golang.org/x/net`; see the next entry.
- **`golang.org/x/net`** - indirect dependency bumped to **v0.64.0** (from v0.62.0), which also moves **`golang.org/x/sync` v0.25.0**, **`golang.org/x/sys` v0.50.0**, **`golang.org/x/term` v0.48.0** and **`golang.org/x/text` v0.44.0**. Clears the `golang.org/x/net` part of [GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051) and [GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052).

## [3.9.5] - 2026-11-19

### Changed

- **Operator release** - Helm chart `version` / `appVersion`, operator image tag, `VERSION_TAG`, and install docs are **3.9.5**.
- **Default component image tags** - controller and router **3.9.5**; NATS **2.15.3** (Makefile `LDFLAGS`, Helm `values.yaml` / `marketplace-values.yaml`, sample CRs, testdata, OLM bundle CSV, `hack/package-helm.sh`).
- **Go 1.26.11** minimum (see `go.mod`). CI, the govulncheck workflow, and the release workflow use the same toolchain. The Dockerfile builder is `golang:1.26.11-alpine3.23`, and the UBI9 minimal digest is refreshed.
- **iofog-go-sdk** - bumped to **`github.com/eclipse-iofog/iofog-go-sdk/v3@v3.9.5`**.

### Fixed

- **Controller Ingress** - when `auth.mode` is `embedded`, prefix `/oidc` is routed to the Controller API port (`controller-api`, 51121), alongside `/api/v3`. External mode does not add that path.

## [3.9.4] - 2026-11-02

### Changed

- **Operator release** - Helm chart `version` / `appVersion`, operator image tag, `VERSION_TAG`, and install docs are **3.9.4**.
- **Default component image tags** - controller and router **3.9.4**; NATS **2.15.2** (Makefile `LDFLAGS`, Helm `values.yaml` / `marketplace-values.yaml`, sample CRs, testdata, OLM bundle CSV, `hack/package-helm.sh`).
- **iofog-go-sdk** - bumped to **`github.com/eclipse-iofog/iofog-go-sdk/v3@v3.9.4`**.
- **Container base images** - refreshed the golang Alpine builder and UBI9 minimal digests in `Dockerfile`. Go stays **1.26.10**.

### Security

- **`golang.org/x/net`** - indirect dependency bumped to **v0.62.0** (from v0.60.0), which also moves **`golang.org/x/sync` v0.24.0**, **`golang.org/x/sys` v0.49.0**, **`golang.org/x/term` v0.47.0**, and **`golang.org/x/text` v0.43.0**. Clears the govulncheck module findings **[GO-2026-6866](https://pkg.go.dev/vuln/GO-2026-6866)** (CVE-2026-97045, HTML raw-text namespace handling in `html.Render`) and **[GO-2026-6860](https://pkg.go.dev/vuln/GO-2026-6860)** (CVE-2026-78661, quadratic text-node coalescing in `html.Parse`). govulncheck reports no call from this module into those symbols.

## [3.9.3] - 2026-10-26

### Changed

- **Operator release** - Helm chart `version` / `appVersion`, operator image tag, `VERSION_TAG`, and install docs are **3.9.3**.
- **Default component image tags** - controller and router **3.9.3**; NATS **2.15.2** (Makefile `LDFLAGS`, Helm `values.yaml` / `marketplace-values.yaml`, sample CRs, testdata, OLM bundle CSV, `hack/package-helm.sh`).
- **iofog-go-sdk** - bumped to **`github.com/eclipse-iofog/iofog-go-sdk/v3@v3.9.3`**.
- **Container base images** - refreshed the golang Alpine builder and UBI9 minimal digests in `Dockerfile`. Go stays **1.26.10**.

## [3.9.2] - 2026-10-20

### Changed

- **Operator release** - Helm chart `version` / `appVersion`, operator image tag, `VERSION_TAG`, and install docs are **3.9.2**. - **Default component image tags** - controller, and router **3.9.2**; NATS **2.15.1-1**
- **Go 1.26.10** minimum (see `go.mod`). CI and the govulncheck workflow use the same toolchain. Clears [GO-2026-6809](https://pkg.go.dev/vuln/GO-2026-6809) (`crypto/x509` distrust of compromised intermediate certificates).
- **iofog-go-sdk** - bumped to **`github.com/eclipse-iofog/iofog-go-sdk/v3@v3.9.2`**.
- **Helm values** — the chart values are the install form (`images`, `auth`, `database`, `services`, and the rest). Flavor stamping sets the CRD group, the default ControlPlane name (`pot` or `iofog`), and image tags. `values.schema.json` is removed. The marketplace form is `marketplace-values.yaml`.
- **Helm annotations** — service and ingress annotations are null when empty, and accept a map or one `key: value` line per annotation. The marketplace form uses the line form. Advanced checkboxes stay on the marketplace form and are not Helm values.

### Security

- **Controller and issuer TLS** - the operator verifies certificates on Controller API calls and on external OIDC login. `controller.https` checks the certificate against the resolved `publicUrl` host (DNS name or LoadBalancer IP) while still dialing the in-cluster Service. `ca.crt` from `controller.secretName` is added to the system trust store when it contains a PEM certificate. External mode accepts optional `auth.issuerCa` (base64 PEM CA or bundle) for a private issuer CA, uses it for the operator login client, and sets `OIDC_ISSUER_TLS_BASE64_CA` on the Controller. Plain `http` issuer URLs still require `auth.insecureAllowHttp`.

## [3.9.1] - 2026-10-10

### Added

- **ControlPlane docs** - CR reference, operator reconcile path, router and NATS, and cluster TLS guides under `docs/controlplane/`, linked from the README.

### Changed

- **Go toolchain** - Go **1.26.9** (from 1.26.6) in `go.mod`, the Dockerfile builder image, and CI workflows.
- **iofog-go-sdk** - bumped to **`github.com/eclipse-iofog/iofog-go-sdk/v3@v3.9.1`**.
- **Default component image tags** - operator, controller, and router **3.9.1**; NATS **2.15.1** (Makefile `LDFLAGS`, Helm `values.yaml` / `values.schema.json`, sample CRs, testdata, OLM bundle CSV, `hack/package-helm.sh`).
- **Release packaging** - Helm chart `version` / `appVersion`, `VERSION_TAG` defaults, and install docs updated to **3.9.1**.
- **Container base images** - builder pin moved to `golang:1.26.9-alpine3.23`; UBI9 minimal digest refreshed in `Dockerfile`.

### Security

- **Go HTTP/2** - toolchain **Go 1.26.9** and indirect **`golang.org/x/net` v0.60.0** (from v0.56.0) clear the govulncheck findings against Go 1.26.6. Reachable traces run through `net/http` and `golang.org/x/net/http2` (`EmbeddedBootstrapLogin` → `http.Client.Do` → `Transport.NewClientConn`, certificate import, and `manager.New` → `ConfigureTransports`). This includes **GO-2026-6603** (CVE-2026-78659, HTTP/2 trailer-header memory exhaustion) and **GO-2026-6611** (CVE-2026-78669, excessive CPU from repeated `SETTINGS_INITIAL_WINDOW_SIZE`).


## [3.9.0] - 2026-09-26

### Changed

- **Release train** - operator promoted to **v3.9.0** GA (from **3.9.0-rc.1**), aligned with Controller **v3.9.0**.
- **iofog-go-sdk** - bumped to **`github.com/eclipse-iofog/iofog-go-sdk/v3@v3.9.0`**.
- **Default component image tags** - operator, controller, and router **3.9.0**; NATS **2.15.0** (Makefile `LDFLAGS`, Helm `values.yaml` / `values.schema.json`, sample CRs, testdata, OLM bundle CSV, `hack/package-helm.sh`).
- **Release packaging** - Helm chart `version` / `appVersion`, `VERSION_TAG` defaults, and install docs updated to **3.9.0**.
- **Container base image** - refreshed UBI9 minimal digest in `Dockerfile`.


## [3.9.0-rc.1] - 2026-09-17

### Changed

- **Release train** - operator aligned with Controller **v3.9.0-rc.1**.
- **iofog-go-sdk** - bumped to **`github.com/eclipse-iofog/iofog-go-sdk/v3@v3.9.0-rc.1`**.
- **Default component image tags** - operator, controller, and router **3.9.0-rc.1**; NATS **2.14.7-rc.1** (Makefile `LDFLAGS`, Helm `values.yaml` / `values.schema.json`, sample CRs, testdata, OLM bundle CSV).
- **Release packaging** - Helm chart `version` / `appVersion`, `VERSION_TAG` defaults, and install docs updated to **3.9.0-rc.1**.
- **Container base image** - refreshed UBI9 minimal digest in `Dockerfile`.

## [3.8.3-rc.2] - 2026-08-26

### Changed

- **Default component image tags** - operator, controller, and router **3.8.3-rc.2**; NATS **2.14.5-rc.1** (Makefile `LDFLAGS`, Helm `values.yaml` / `values.schema.json`, sample CRs, testdata, OLM bundle CSV, `hack/package-helm.sh`).
- **Container base image** - refreshed UBI9 minimal digest in `Dockerfile`.
- **Helm schema defaults** - controller/router/NATS image defaults aligned with the **3.8.3-rc.2** train.

### Security

- **gorilla/websocket** - bumped indirect dependency to **`v1.5.3`** (from **`v1.5.0`**) to address **GO-2026-6278** (cryptographically weak PRNG for WebSocket mask key), reported by `govulncheck` via the embedded Controller login HTTP client path (`internal/auth/controllerlogin/embedded.go`).

## [3.8.3-rc.1] - 2026-08-21

### Changed

- **Go toolchain** - Go **1.26.6** (from 1.26.5) in `go.mod`, Dockerfile builder image, and CI workflows.
- **iofog-go-sdk** - bumped to **`github.com/eclipse-iofog/iofog-go-sdk/v3@v3.8.3-rc.1`**.
- **Default component image tags** - operator, controller, and router **3.8.3-rc.1**; NATS **2.14.5-rc.1** (Makefile `LDFLAGS`, sample CR, OLM bundle CSV).
- **Release packaging** - Helm chart `version` / `appVersion`, `VERSION_TAG` defaults, and install docs updated to **3.8.3-rc.1**.
- **Container base image** - refreshed UBI9 minimal digest in `Dockerfile`.
- **Quality tooling** - golangci-lint pinned to **v2.12.2**.

## [3.8.2] - 2026-07-25

### Changed

- **iofog-go-sdk** - bumped to **`github.com/eclipse-iofog/iofog-go-sdk/v3@v3.8.2`**.
- **Default component image tags** - operator and controller **3.8.2**; router **3.8.2**; NATS **2.14.3-2** (Makefile `LDFLAGS`, Helm `values.yaml`, OLM bundle CSV).
- **Release packaging** - Helm chart `version` / `appVersion`, `VERSION_TAG` defaults, and install docs updated to **3.8.2**.
- **Container base image** - refreshed UBI9 minimal digest in `Dockerfile`.

### Fixed

- **NATS default in samples and OLM bundle** - `config/cr/controlplane.yaml` and bundle CSV example now use **`2.14.3-1`** instead of stale **`2.12.4`** (Makefile and Helm were already correct in 3.8.1).

## [3.8.1] - 2026-07-10

### Changed

- **Go toolchain** - Go **1.26.5** (from 1.26.4) in `go.mod`, Dockerfile builder image, and CI workflows.
- **iofog-go-sdk** - bumped to **`github.com/eclipse-iofog/iofog-go-sdk/v3@v3.8.1`**.
- **Default component image tags** - operator, controller, and router **3.8.1**; NATS **2.14.3-1** (Makefile `LDFLAGS`, Helm `values.yaml`, OLM bundle CSV).
- **Release packaging** - Helm chart `version` / `appVersion`, `VERSION_TAG` defaults, and install docs updated to **3.8.1**.

### Fixed

- **NATS default image tag** - `NATS_IMAGE_TAG` and Helm defaults now use **`2.14.3-1`** instead of the incorrect **`3.8.0`** component-train tag.

## [3.8.0] - End of June 2026

### Added

- **Dual-mirror publish model** - identical source tree; Eclipse (`iofog.org/v3`) and Datasance (`datasance.com/v3`) flavors differ at CI publish time (container registry, CRD API group, Helm index URL, OCI labels).
- **ControlPlane auth schema** - `spec.auth.mode: embedded | external` with bootstrap credentials (`username`, `password`, optional `passwordSecretRef`) or external OIDC (`issuerUrl`, `client.id`, `client.secret`); optional embedded-only `consoleClient`, rate limits, and session store.
- **Controller v3.8 env mapping** - operator maps `AUTH_*`, `OIDC_*`, and `CONSOLE_*` env vars into the Controller pod per Controller `env-mapping.js`.
- **Operator → Controller API auth** - embedded: `POST /api/v3/user/login` with bootstrap creds from Secret; external: OAuth2 `client_credentials` via issuer `.well-known/openid-configuration` discovery.
- **NATS hub** - optional `spec.nats` block (JetStream storage, enable/disable); NATS services and ingress fields on ControlPlane.
- **Vault integration** - optional `spec.vault` block; operator creates credentials Secret and injects `VAULT_*` env vars.
- **In-repo Helm chart** at `charts/iofog-operator/`; published to each mirror's gh-pages on `v*` tags.
- **GitHub Actions CI** - `ci.yml` preflight on PR/`develop`; `release.yml` and `govulncheck.yml` on tags; `azure-pipelines.yml` removed.
- **OLM** - package `iofog-operator`, channel `stable`; flavor-aware bundle via `make bundle`.
- **Release artifacts per flavor** - manifest tarballs (`manifests-iofog-*`, `manifests-datasance-*`), OLM bundle images, Helm chart index entries.

### Deprecated

- **[Datasance/helm](https://github.com/Datasance/helm)** - standalone Helm repo (`https://datasance.github.io/helm`, chart `pot`) is retired. Charts ship from **`charts/iofog-operator/`** in this repository and publish to each mirror's gh-pages (`https://datasance.github.io/iofog-operator`, `https://eclipse-iofog.github.io/iofog-operator`). Redirect README stub: [`docs/helm/datasance-helm-deprecation-README.md`](docs/helm/datasance-helm-deprecation-README.md).

### Changed

- **Go toolchain** - Go **1.26.4**; module path **`github.com/eclipse-iofog/iofog-operator/v3`**; SDK **`github.com/eclipse-iofog/iofog-go-sdk/v3@v3.8.0`** train.
- **Default component images** - `ghcr.io/eclipse-iofog/*` (Eclipse) or `ghcr.io/datasance/*` (Datasance); `spec.images` overrides defaults.
- **Controller spec** - `publicUrl`, `trustProxy`, `consoleUrl`, `consolePort`; URL defaulting from ingress host or LoadBalancer IP.
- **Reconcile hot-path** - patch Services and Ingresses on spec change; restart Controller pods when auth or DB secrets change.
- **Copyright** - per-file headers removed; sole attribution in root `NOTICE`.
- **NATS TLS env** - `NATS_SSL_DIR` renamed to `NATS_TLS_DIR` (align with Controller v3.8).

### Removed

- **v3.7 in-place upgrade path** - see [Migration](#migration-greenfield-v380) below.
- **Application CRD and reconciler** - operator scope is **ControlPlane only**; deploy applications via **potctl**, **iofogctl**, or **iofog-go-sdk** (`pkg/apps`). `OPERATOR_DEPLOY_API_VERSION` build arg removed.
- **Keycloak auth fields** on ControlPlane - `auth.url`, `realm`, `realmKey`, `ssl`, `viewerClient`; all `KC_*` Controller env vars.
- **Keycloak Admin API** - `UpdateECNViewerClientRootURL` and console client IdP registration removed; `NoopUpdater` stub for future OIDC admin.
- **Controller ecnViewer fields** - `ecnViewerPort`, `ecnViewerUrl` dropped from ControlPlane spec.
- **Legacy PoT runtime identifiers** - `pot` naming scrubbed from labels, leader election ID, and samples (product strings `Datasance PoT` / `Eclipse ioFog` remain in docs/CSV where appropriate).

### Security

- Bootstrap passwords stored in Kubernetes Secrets; never logged or written to CR status.
- `make quality` gate: golangci-lint, gosec, govulncheck.

### Migration (greenfield v3.8.0)

**v3.8.0 is a greenfield release.** There is no supported upgrade from v3.7.x.

1. **Uninstall** the legacy operator deployment and **delete v3.7 CRDs** (`ControlPlane`, `Application`, and any flavor-specific variants).
2. **Rewrite ControlPlane manifests** - replace Keycloak `auth` block with embedded or external OIDC per [`config/cr/controlplane.yaml`](config/cr/controlplane.yaml) (flavor-specific samples ship in release manifest tarballs).
3. **Migrate application workloads** - export app definitions from removed `Application` CRs; redeploy with potctl, iofogctl, or the Go SDK. Pass API version per flavor (`iofog.org/v3` or `datasance.com/v3`) via CLI/SDK options.
4. **Install v3.8** using your mirror's channel:
   - **Helm (recommended)** - add the mirror-specific repo, then `helm install`:
     - Eclipse: `https://eclipse-iofog.github.io/iofog-operator`
     - Datasance: `https://datasance.github.io/iofog-operator`
   - **Manifest tarballs** - `manifests-iofog-<version>.tar.gz` or `manifests-datasance-<version>.tar.gz` from GitHub Releases.
   - **OLM** - `ghcr.io/eclipse-iofog/operator-bundle:<version>` or `ghcr.io/datasance/operator-bundle:<version>`.
5. **Deprecate [Datasance/helm](https://github.com/Datasance/helm)** - use the in-repo chart published to gh-pages above.

See [README.md](README.md) for install examples and dual-mirror workflow.

## [3.0.0] - 2022-05-09

### Changed

- Update CRDs and CR from v1beta1 to v1 to be Kubernetes v1.22+ compliant

## [3.0.0-beta1] - 2021-08-13

- No changes since alpha2

## [3.0.0-alpha2] - 2021-07-28

### Added

- Support for Base URLs for ioFog Controllers

## [3.0.0-alpha1] - 2021-03-11

### Added

- Reproduce entire project using Operator Framework v1.3.0
- Upgrade Operator SDK to 0.15.2 to avoid modules import error
- Add Status.Conditions to ControlPlane type and reconciler logic

### Changed

- Refactor ControlPlane reconciler runtime into more obvious state machine

### Removed

- Cluster Role Binding from Port Manager

## [2.0.1] - 2020-10-02

### Removed

- Router HTTP Port from Load Balancer

## [2.0.0] - 2020-08-05

### Added

- Remove Kubelet

### Fixed

- Increase LB timeouts
- Increase Controller readiness probe delay
- Change Router liveness probe to readiness
- Service accounts creation failure
- Fix rollout policies for all components

## [2.0.0-beta3] - 2020-04-23

### Added

- Use Proxy and Router images in Controller env vars
- Increase wait time for Router IP
- Refactor for parallel reconciliation

### Fixed

- Update go-sdk module with WaitForLoadBalancer fix
- Fix CR errors

## [2.0.0-beta2] - 2020-04-06

### Added

- Add retries to ioFog Controller client
- Add IsSupportedCustomResource
- Add Proxy service to ControlPlaneSpec
- Add CR helper functions to iofog pkg
- Refactor Kog to ControlPlane and make more optional fields in API type
- Add RouterImage to Kog spec

## [2.0.0-beta] - 2020-03-12

### Added

- Upgrade go-sdk to v2
- Make PVC creation optional
- Add PV for Controller sqlite db

## [2.0.0-alpha] - 2020-03-10

### Added

- Replace env var with API call to Controller for default Router
- Add port manager env vars
- Add Skupper loadbalancer IP and router ports to Controller env vars
- Add PortManagerImage to Kog ControlPlane
- Add env vars for Port Manager
- Add readiness probe to Port Manager
- Deploy Port Manager
- Deploy Skupper Router

### Fixed

- Consolidate usage of iofog client and reorganize controller reconciliation
- Removes all references to Connector

[Unreleased]: https://github.com/eclipse-iofog/iofog-operator/compare/v3.9.6...HEAD
[3.9.6]: https://github.com/eclipse-iofog/iofog-operator/compare/v3.9.5...v3.9.6
[3.9.5]: https://github.com/eclipse-iofog/iofog-operator/compare/v3.9.4...v3.9.5
[3.9.4]: https://github.com/eclipse-iofog/iofog-operator/compare/v3.9.3...v3.9.4
[3.9.3]: https://github.com/eclipse-iofog/iofog-operator/compare/v3.9.2...v3.9.3
[3.9.2]: https://github.com/eclipse-iofog/iofog-operator/compare/v3.9.1...v3.9.2
[3.9.1]: https://github.com/eclipse-iofog/iofog-operator/compare/v3.9.0...v3.9.1
[3.9.0]: https://github.com/eclipse-iofog/iofog-operator/compare/v3.9.0-rc.1...v3.9.0
[3.9.0-rc.1]: https://github.com/eclipse-iofog/iofog-operator/compare/v3.8.3-rc.2...v3.9.0-rc.1
[3.8.3-rc.2]: https://github.com/eclipse-iofog/iofog-operator/compare/v3.8.3-rc.1...v3.8.3-rc.2
[3.8.3-rc.1]: https://github.com/eclipse-iofog/iofog-operator/compare/v3.8.2...v3.8.3-rc.1
[3.8.2]: https://github.com/eclipse-iofog/iofog-operator/compare/v3.8.1...v3.8.2
[3.8.1]: https://github.com/eclipse-iofog/iofog-operator/compare/v3.8.0...v3.8.1
[3.8.0]: https://github.com/eclipse-iofog/iofog-operator/compare/v3.0.0...v3.8.0
[3.0.0]: https://github.com/eclipse-iofog/iofog-operator/compare/v3.0.0-beta1...v3.0.0
[3.0.0-beta1]: https://github.com/eclipse-iofog/iofog-operator/compare/v3.0.0-alpha2...v3.0.0-beta1
[3.0.0-alpha2]: https://github.com/eclipse-iofog/iofog-operator/compare/v3.0.0-alpha1...v3.0.0-alpha2
[3.0.0-alpha1]: https://github.com/eclipse-iofog/iofog-operator/compare/v2.0.1...v3.0.0-alpha1
[2.0.1]: https://github.com/eclipse-iofog/iofog-operator/compare/v2.0.0...v2.0.1
[2.0.0]: https://github.com/eclipse-iofog/iofog-operator/compare/v2.0.0-beta3...v2.0.0
[2.0.0-beta3]: https://github.com/eclipse-iofog/iofog-operator/compare/v2.0.0-beta2...v2.0.0-beta3
[2.0.0-beta2]: https://github.com/eclipse-iofog/iofog-operator/compare/v2.0.0-beta...v2.0.0-beta2
[2.0.0-beta]: https://github.com/eclipse-iofog/iofog-operator/compare/v2.0.0-alpha...v2.0.0-beta
[2.0.0-alpha]: https://github.com/eclipse-iofog/iofog-operator/tree/v2.0.0-alpha
