#!/usr/bin/env bash
# Check that the packaged Helm chart installs the component images set in the Makefile.
# The operator version is a placeholder, so a tag that comes from the operator version always fails.
# Usage: IMAGE_REGISTRY=ghcr.io/eclipse-iofog OPERATOR_CRD_GROUP=iofog.org hack/check-helm-images.sh <datasance|iofog>
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

FLAVOR="${1:?usage: $0 <datasance|iofog>}"
: "${IMAGE_REGISTRY:?IMAGE_REGISTRY is required}"
VERSION="0.0.0-check"
CHART="dist/iofog-operator-${VERSION}.tgz"
trap 'rm -f "$CHART"' EXIT

hack/package-helm.sh "$FLAVOR" "$VERSION" >/dev/null

tag() { sed -nE "s/^$1_IMAGE_TAG \?= *([^ ]+) *$/\1/p" Makefile; }
want="$(sort <<EOF
${IMAGE_REGISTRY}/controller:$(tag CONTROLLER)
${IMAGE_REGISTRY}/nats:$(tag NATS)
${IMAGE_REGISTRY}/operator:${VERSION}
${IMAGE_REGISTRY}/router:$(tag ROUTER)
EOF
)"

for values in values.yaml marketplace-values.yaml; do
	got="$(tar -xzOf "$CHART" "iofog-operator/${values}" |
		grep -oE '[a-z0-9./-]+/(operator|controller|router|nats):[^"[:space:]]+' | sort -u)"
	if [[ "$got" != "$want" ]]; then
		echo "Images in ${values} of the ${FLAVOR} chart differ from the Makefile (< Makefile, > chart):" >&2
		diff <(echo "$want") <(echo "$got") >&2 || true
		exit 1
	fi
done
echo "Images in the ${FLAVOR} chart match the Makefile."
