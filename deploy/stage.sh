#!/bin/bash
# Builds the services for the HTPC and copies them with the units to /tmp/htpc-power there.
# Then, in a terminal on the HTPC: sudo /tmp/htpc-power/install.sh
set -euo pipefail
cd "$(dirname "$0")/.."

host=user@htpc
build=$(mktemp -d)
trap 'rm -rf "$build"' EXIT

CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$build/" ./cmd/...
cp systemd/*.service deploy/install.sh "$build/"
mkdir "$build/user"
cp systemd/user/*.service "$build/user/"
cp udev/*.rules "$build/"
ssh "$host" 'rm -rf /tmp/htpc-power && mkdir /tmp/htpc-power'
scp -q -r "$build"/* "$host:/tmp/htpc-power/"
echo "staged on $host:/tmp/htpc-power; next, on the HTPC: sudo /tmp/htpc-power/install.sh"
