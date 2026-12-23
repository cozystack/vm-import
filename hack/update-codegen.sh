#!/usr/bin/env bash
# Regenerates the deepcopy functions and the CRDs the migration-controller
# chart installs.
set -o errexit
set -o nounset
set -o pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

CONTROLLER_GEN="go run sigs.k8s.io/controller-tools/cmd/controller-gen@v0.16.4"

${CONTROLLER_GEN} object:headerFile="hack/boilerplate.go.txt" paths="./api/..."
${CONTROLLER_GEN} crd paths="./api/..." output:crd:artifacts:config=packages/system/migration-controller/definitions
