#!/bin/bash
# Builds the services and copies them with the units to /tmp/htpc-power on the HTPC.
# Then, in a terminal on the HTPC: sudo /tmp/htpc-power/install.sh
set -euo pipefail
cd "$(dirname "$0")/.."

host=${1:?usage: deploy/stage.sh user@htpc}
build=$(mktemp -d)
trap 'rm -rf "$build"' EXIT

CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$build/" ./cmd/...
cp systemd/*.service udev/*.rules deploy/install.sh deploy/htpc-power.env "$build/"
mkdir "$build/user"
cp systemd/user/*.service "$build/user/"
ssh "$host" 'rm -rf /tmp/htpc-power && mkdir /tmp/htpc-power'
scp -q -r "$build"/* "$host:/tmp/htpc-power/"
echo "staged on $host:/tmp/htpc-power; next, on the HTPC: sudo /tmp/htpc-power/install.sh"
