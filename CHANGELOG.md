# Changelog

Notable changes of each release. Versions are dates: `vYYYY.MM.DD`, with `.1`, `.2` and so on for further releases on
the same day.

## Unreleased

### Changed

- **Log:** the message about the connection to the KNX gateway contains its URL and the OAuth client, the
  warning without a connection contains the URL.

## 2027-01-01

First release: a web interface for the Zigbee devices of one or more Tasmota bridges. Not every function has been tested
with real hardware yet; the [roadmap](https://github.com/Noschvie/tasmota-zigbee-web/blob/main/ROADMAP.md) shows which
ones are confirmed.

### Added

- **Devices:** list with live state, power, brightness, color temperature, lamp type, sensor readings, renaming, probing,
  pairing and removing.
- **Attributes, reporting and bindings:** read and change them on the page of a device.
- **Groups and scenes:** control several devices with one Zigbee message, store and recall scenes.
- **Map:** which devices hear each other, how well, and the best connection of each to the bridge.
- **Several bridges** in one installation, with a tree of bridges and devices.
- **KNX:** with the [Semantic KNX Gateway](https://github.com/Noschvie/semantic-knx-gateway), group addresses switch and
  dim lamps and get their status, and the contacts of door sensors.
- **Sign-in** with Keycloak. It can be switched off for a trusted network.
- **Log** also to a syslog server.
- **Docker image** for amd64 and arm64: `ghcr.io/noschvie/tasmota-zigbee-web`.
