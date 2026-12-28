#!/bin/sh
set -eu
context=$(mktemp -d)
trap 'rm -f "$context/graft"; rmdir "$context"' EXIT
CGO_ENABLED=0 GOOS=linux go build -trimpath -o "$context/graft" .
docker build --load -f ../deploy/Dockerfile -t "${1:-graft-operator:local}" "$context"
