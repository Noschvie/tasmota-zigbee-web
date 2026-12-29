# Roadmap

As of December 2026. This is a hobby project: the order can change, and there are no dates. How the functions work is
described in the [README](README.md).

## Done

All functions below are tested against a simulated bridge and a simulated KNX gateway. "Confirmed" means that a function
also worked with real hardware, so far one Tasmota bridge with one dimmable lamp.

| Function | Real hardware |
|---|---|
| Device list with live state | Confirmed |
| Showing power and brightness of a lamp | Confirmed |
| Choosing the lamp type, which hides controls the lamp does not have | Confirmed |
| Switching and dimming a lamp | Confirmed |
| Setting the color temperature | Not confirmed yet |
| Pairing, renaming, probing and removing devices | Not confirmed yet |
| Sensor readings, reading and writing attributes | Not confirmed yet |
| Groups and scenes | Not confirmed yet |
| Reporting and bindings | Not confirmed yet |
| Map of the network | Not confirmed yet |
| KNX: switch, brightness and their status, datapoints chosen from a list | Not confirmed yet |

## Next

- Test the functions that are not confirmed yet with a real bridge, real devices and a real KNX bus, and fix what
  differs from the simulation.

## Later

The order is not decided.

- Sign-in with Keycloak. Until then, run the program only in a trusted network.
- Automated browser tests, tests of reconnects and outages, and a first release with a version number.
- Restricted rights (ACL) for the MQTT user.
- JSON API for other programs.
- Several bridges in one installation.
- Help with the configuration of devices, based on the device descriptions of Zigbee2MQTT.
- Schedules for thermostats.

## On hold

- Setting the color of lamps: there is no color lamp to test with.
- Dimming with a long key press from KNX (data type 3.007): it probably needs an addition to the KNX gateway first.
