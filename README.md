# htpc-power

Keeps the HTPC (the HTPC) and the LG TV in step: the TV turns on when the HTPC wakes, and the
HTPC sleeps when the TV is turned off, but not while Steam downloads or processes shaders.

| Program        | What it does                                                                 |
|----------------|------------------------------------------------------------------------------|
| `tv-wake`      | Sends Wake-on-LAN to the TV at boot and after resume.                        |
| `tv-off-sleep` | Follows the TV's power state over its webOS API and asks logind to suspend; retries while a sleep lock refuses. |
| `steam-busy`   | Holds a logind `block-weak` sleep lock while Steam downloads or processes shaders. |

The TV is controlled over the network because the Arc B580's HDMI port has no CEC.

`udev/92-controller-tv-wake.rules` starts `tv-wake-controller@<device>` for each Bluetooth
controller: it turns the TV on when the controller connects and when its Home button is
pressed (at most every 30 s), like a console, also while the HTPC stays awake for a download.

## Deploy

```sh
go test -race ./...
deploy/stage.sh                     # on the Mac: builds and copies to htpc:/tmp/htpc-power
sudo /tmp/htpc-power/install.sh     # on the HTPC, in a terminal
```

On the first start `tv-off-sleep` has no pairing key: turn the TV on and accept the prompt
with the remote. The key is kept in `/var/lib/private/tv-off-sleep/client-key`.

## Roll back

The first commit holds the Python versions as they were installed. Restore them with
`git show 64df2fd:legacy-python/<name>` and the units from the same commit.
