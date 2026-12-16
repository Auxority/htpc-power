#!/bin/bash
# Installs the staged services on the HTPC, replacing the Python versions, and removes the staging folder.
set -euo pipefail
staged=$(dirname "$(readlink -f "$0")")

systemctl stop tv-off-sleep steam-busy
install -m 0755 "$staged"/tv-wake "$staged"/tv-off-sleep "$staged"/steam-busy /usr/local/bin/
install -m 0644 "$staged"/*.service /etc/systemd/system/
# bscpylgtv's pairing key; the Go version stores its own and pairs again.
rm -f /var/lib/private/tv-off-sleep/key.sqlite
systemctl daemon-reload
systemctl enable tv-wake tv-off-sleep steam-busy
systemctl start steam-busy tv-off-sleep
rm -rf "$staged"
echo "installed; accept the pairing prompt on the TV (shown while the TV is on)"
