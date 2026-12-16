# htpc-power

Our living-room PC (the HTPC) runs Steam on the TV, and we want it to behave like a console.
Turn the TV off, and the PC goes to sleep. Pick up the controller, and the TV comes back on.
Nobody has to remember a second power button.

Two things make that harder than it sounds:

- **The PC and the TV cannot talk to each other.** Consoles use HDMI-CEC for this, but the
  Intel Arc B580 in the HTPC has no CEC. So the TV never tells the PC that it turned off, and
  the PC cannot turn the TV on.
- **Sleep at the wrong moment costs more than it saves.** If Steam is in the middle of a
  download or processes shaders, sleep stops that work. The next time someone wants to play,
  the game is still not ready.

These programs do the job over the home network instead of over HDMI.

## What happens

- **You turn the TV off.** After 60 seconds, the PC goes to sleep. The wait gives you time to
  change your mind: our TV took 21 and 43 seconds to come back on, and a shorter wait put the
  PC to sleep while the TV started again.
- **Steam is busy.** While Steam downloads or processes shaders, the PC stays awake with the
  TV off. When Steam is done, the PC goes to sleep.
- **The PC wakes up.** The TV turns on.
- **You press the Home button on the controller.** The TV turns on, like with a PS4. This also
  works while the PC stays awake for a download, so the next person who picks up the
  controller does not need to find the remote.

## How it works

| Program        | What it does |
|----------------|--------------|
| `tv-off-sleep` | Watches the TV's power state over LG's webOS network API. When the TV turns off, it asks logind to suspend, and tries again while Steam holds the PC awake. |
| `steam-busy`   | Reads Steam's content log and the process list every second. While Steam is busy, it holds a logind sleep lock. |
| `tv-wake`      | Turns the TV on with Wake-on-LAN: at boot, after resume, when a Bluetooth controller connects, and when its Home button is pressed. |

`udev/92-controller-tv-wake.rules` starts one `tv-wake-controller@<device>` service for each
Bluetooth controller that connects.

The sleep lock is `block-weak`. It stops the TV-off sleep, but it does not stop sleep that you
ask for yourself. When you pick Sleep in Steam, the PC sleeps, also during a download.

## Deploy

The setup expects an LG webOS TV, a Linux PC with systemd, and Steam in a gamescope session.
The TV's IP address, MAC address and certificate fingerprint are in the units in `systemd/`.
To use another TV, change them there. This command shows the fingerprint:

```sh
openssl s_client -connect TV_IP:3001 </dev/null | openssl x509 -noout -fingerprint -sha256
```

To build and install:

```sh
go test -race ./...
deploy/stage.sh                     # on the Mac: builds and copies to htpc:/tmp/htpc-power
sudo /tmp/htpc-power/install.sh     # on the HTPC, in a terminal
```

On the first start, `tv-off-sleep` is not paired with the TV yet. Turn the TV on and accept
the prompt with the remote. The key is kept in `/var/lib/private/tv-off-sleep/client-key`.

## Known limits

- The lock does not stop Steam's own idle-sleep timer, because Steam runs as the same user
  that holds the lock. If that timer is on, it can put the PC to sleep during a download.
- If another device on the same HDMI switch wakes on CEC (our NVIDIA Shield did), the switch
  can jump to that device when the TV turns on. The TV then shows "No signal". Turn off the
  wake-on-TV setting of that device.

## Roll back

This started as three Python scripts. The first commit holds them as they were installed.
Restore them with `git show 64df2fd:legacy-python/<name>` and the units from the same commit.
