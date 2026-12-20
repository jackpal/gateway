#!/usr/bin/env bash

set -euo pipefail

SCRIPT_DIR=$( cd -- "$( dirname -- "${BASH_SOURCE[0]}" )" &> /dev/null && pwd )

TOP_DIR="${SCRIPT_DIR}/.."

cd "${TOP_DIR}"

# Check that tests pass on local os / architecture.
go test ./...

# Check that the library builds on all supported OSs.
# Note that "plan9" is included to exercise gateway_unimplemented.go.
for target in \
    "darwin/amd64" \
    "darwin/arm64" \
    "ios/arm64" \
    "dragonfly/amd64" \
    "freebsd/amd64" \
    "linux/amd64" \
    "linux/s390x" \
    "android/arm64" \
    "netbsd/amd64" \
    "openbsd/amd64" \
    "plan9/amd64" \
    "solaris/amd64" \
    "illumos/amd64" \
    "windows/amd64"
do
    GOOS="${target%/*}" GOARCH="${target#*/}" go build
done

# Compile test binaries for non-host targets to catch build errors in tests.
for target in \
    "darwin/amd64" \
    "dragonfly/amd64" \
    "freebsd/amd64" \
    "netbsd/amd64" \
    "openbsd/amd64" \
    "windows/amd64" \
    "solaris/amd64" \
    "linux/s390x"
do
    GOOS="${target%/*}" GOARCH="${target#*/}" go test -c -o /dev/null
done
