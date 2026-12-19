# htpc-power

Lets a living-room Steam PC follow the TV like a console, without HDMI-CEC.

Without CEC, the PC cannot tell that the TV turned off, and it cannot turn the TV on or off.
These programs do both over the network, with an LG webOS TV:

- When the TV turns off, the PC sleeps after 60 s, unless Steam downloads or processes shaders.
- When the PC goes to sleep some other way or shuts down, such as Sleep or Shut down in Steam, the TV turns off.
- When the PC wakes, the TV turns on.
- When a Bluetooth controller connects or its Home button is pressed, the TV turns on.
