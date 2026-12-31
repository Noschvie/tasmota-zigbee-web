# Roadmap

As of December 2026. This is a hobby project: the order can change, and there are no dates. How the functions work is
described in the [README](README.md).

## Done

All functions below are tested against a simulated bridge, KNX gateway and Keycloak. "Confirmed" means that a function
also worked with real hardware, so far two Tasmota bridges, one dimmable lamp and one door sensor, and one KNX bus with its
gateway.

| Function | Real hardware |
|---|---|
| Device list with live state | Confirmed |
| Showing power and brightness of a lamp | Confirmed |
| Choosing the lamp type, which hides controls the lamp does not have | Confirmed |
| Switching and dimming a lamp | Confirmed |
| Setting the color temperature | Not confirmed yet |
| Pairing and removing devices | Confirmed |
| Renaming and probing devices | Not confirmed yet |
| Sensor readings: contact and housing of a door sensor | Confirmed |
| Other sensor readings, reading and writing attributes | Not confirmed yet |
| Groups and scenes | Not confirmed yet |
| Reporting and bindings | Not confirmed yet |
| Map of the network | Confirmed |
| KNX: switching a lamp and sending its on/off status to the bus | Confirmed |
| KNX: dimming with a long key press (data type 3.007) | Confirmed |
| KNX: setting the brightness (data type 5.001) and sending its status to the bus | Not confirmed yet |
| KNX: brightness when switched on | Not confirmed yet |
| KNX: datapoints chosen from a list | Confirmed |
| KNX: sending the contact and the housing of a door sensor to the bus | Not confirmed yet |
| Sending the log to a syslog server | Confirmed |
| Sign-in with Keycloak | Not confirmed yet |
| Several bridges in one installation | Confirmed |

## Next

- Test the functions that are not confirmed yet with real hardware, and fix what differs from the simulation.

## Later

The order is not decided.

- Automated browser tests, tests of reconnects and outages, and a first release with a version number.
- Restricted rights (ACL) for the MQTT user.
- JSON API for other programs.
- Help with the configuration of devices, based on the device descriptions of Zigbee2MQTT.
- Schedules for thermostats.

## On hold

- Setting the color of lamps: there is no color lamp to test with.
