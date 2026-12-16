#!/bin/bash
# Installs the staged services and removes the staging folder.
# Run it with sudo from the account that runs Steam.
set -euo pipefail
staged=$(dirname "$(readlink -f "$0")")
user=${SUDO_USER:?run this with sudo from the account that runs Steam}
settings=/etc/htpc-power.env

if [ ! -f "$settings" ]; then
	# tv-find prints one block of settings for each TV that answers.
	found=$("$staged"/tv-find) || true
	echo "$found"
	if [ "$(grep -c '^TV_IP=' <<<"$found")" = 1 ]; then
		echo "$found" >"$settings"
		echo "saved in $settings"
	else
		install -m 0644 "$staged"/htpc-power.env "$settings"
		echo "no single TV found: fill in $settings, then run this again"
		exit 1
	fi
fi
install -m 0755 "$staged"/tv-wake "$staged"/tv-off-sleep "$staged"/steam-busy "$staged"/tv-find /usr/local/bin/
install -m 0644 "$staged"/*.service /etc/systemd/system/
install -D -m 0644 "$staged"/user/steam-busy.service /etc/systemd/user/steam-busy.service
install -m 0644 "$staged"/*.rules /etc/udev/rules.d/
udevadm control --reload
systemctl daemon-reload
systemctl enable tv-wake tv-off-sleep
systemctl --global enable steam-busy
systemctl restart tv-off-sleep
# Start it in the running session now; later logins start it themselves.
systemctl --user -M "$user@" daemon-reload
systemctl --user -M "$user@" restart steam-busy
rm -rf "$staged"
echo "installed"
