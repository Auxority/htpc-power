#!/bin/bash
# Installs the staged services on the HTPC and removes the staging folder.
set -euo pipefail
staged=$(dirname "$(readlink -f "$0")")
user=user

systemctl stop tv-off-sleep
# steam-busy moved from a system service to a user service in the user's session.
if [ -f /etc/systemd/system/steam-busy.service ]; then
	systemctl disable --now steam-busy
	rm /etc/systemd/system/steam-busy.service
fi
install -m 0755 "$staged"/tv-wake "$staged"/tv-off-sleep "$staged"/steam-busy /usr/local/bin/
install -m 0644 "$staged"/*.service /etc/systemd/system/
install -D -m 0644 "$staged"/user/steam-busy.service /etc/systemd/user/steam-busy.service
install -m 0644 "$staged"/*.rules /etc/udev/rules.d/
udevadm control --reload
# bscpylgtv's pairing key; the Go version keeps its own.
rm -f /var/lib/private/tv-off-sleep/key.sqlite
systemctl daemon-reload
systemctl enable tv-wake tv-off-sleep
systemctl --global enable steam-busy
systemctl start tv-off-sleep
# Start it in the running session now; later logins start it themselves.
systemctl --user -M "$user@" daemon-reload
systemctl --user -M "$user@" restart steam-busy
rm -rf "$staged"
echo "installed"
