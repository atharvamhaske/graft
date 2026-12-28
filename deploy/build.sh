#!/bin/sh
set -eu
context=$(mktemp -d)
trap 'rm -f "$context/graft"; rmdir "$context"' EXIT
CGO_ENABLED=0 GOOS=linux go build -trimpath -o "$context/graft" "${2:-.}"
docker build --load -f deploy/Dockerfile -t "${1:-graft:local}" "$context"
