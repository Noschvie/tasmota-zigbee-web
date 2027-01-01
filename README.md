# tasmota-zigbee-web

Web interface for the Zigbee devices of one or more Tasmota bridges, e.g. a SONOFF Zigbee Bridge Pro. It needs neither
Domoticz nor MQTT over WebSocket: one Go program talks to the MQTT broker and serves the pages.

**Status:** The pages control and show devices, attributes, groups with scenes, a map of the network and KNX group
addresses. Users sign in with [Keycloak](#sign-in-keycloak). The sign-in can be switched off, but then everyone who
reaches the port can also remove devices: do that **only in a trusted network**.

Most functions have only been tested with a simulated bridge so far. The [roadmap](ROADMAP.md) shows what is
confirmed with real hardware, what comes next and what is on hold.

| Page | Content |
|---|---|
| Devices | All devices with their state, power switch or readings |
| Device | Readings, power, brightness, color temperature, name, addresses, KNX group addresses, attributes, reporting, bindings, endpoints and clusters, probe, removal |
| Groups | All groups with their devices, scenes and a power switch; new groups |
| Group | Power, brightness and color temperature of all its devices, adding and removing devices, scenes |
| Map | Which devices hear each other, how well, and the best connection of each to the bridge |
| Pairing | Opens the network for 60 seconds and lists the devices that join |
| Service | Device name and topic of the bridge, state of broker, bridge and KNX gateway, running and failed commands |

The heading of every page names the bridge (its `DeviceName`, otherwise the topic), with its host name and its IP address
as a link to the Tasmota web interface. On the page of a device, the host name is left out where the line is too short.
All pages follow the bridge live.

## Start

1. Create a dedicated MQTT user, e.g. `mosquitto_passwd <password file> tasmota-zigbee-web`, and reload Mosquitto. Its
   listener stays as it is.
2. `cp .env.example .env`, then set `MQTT_BROKER`, `MQTT_PASSWORD` and `TASMOTA_TOPIC`, and either the variables of the
   [sign-in](#sign-in-keycloak) or `AUTH_DISABLED=true`.
3. `mkdir -p volumes/data`, owned by UID 1000, or set `USER_ID` and `GROUP_ID`.
4. `docker compose up -d`, then open `http://<host>:8092/`.

This uses the image of the newest [release](https://github.com/Noschvie/tasmota-zigbee-web/releases); the
[changelog](CHANGELOG.md) lists the changes. To update, run `docker compose pull && docker compose up -d`. `IMAGE_TAG` in
`.env` selects another image: a release such as `2026.12.31`, or `main` for the current, unreleased state. The status bar
shows the running version. `docker compose up -d --build` builds the image from the checkout instead.

If Mosquitto runs in a container, both need a common Docker network (see the end of `docker-compose.yml`).

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `AUTH_DISABLED` | `false` | `true` switches the sign-in off; the `OIDC_` variables are then ignored |
| `OIDC_ISSUER_URL` | – | Required for the sign-in. Address of the Keycloak realm as the browser sees it, e.g. `https://keycloak.example.org/realms/home` |
| `OIDC_INTERNAL_URL` | – | Optional. The same realm as the container reaches it, e.g. `http://keycloak:8080/realms/home` |
| `OIDC_CLIENT_ID` | `tasmota-zigbee-web` | Client in Keycloak |
| `OIDC_CLIENT_SECRET` | – | Required for the sign-in. Secret of the client |
| `OIDC_CALLBACK_URL` | – | Required for the sign-in. Address of this application in the browser, with `BASE_PATH` and `/auth/callback` |
| `OIDC_COOKIE_SECURE` | `true` | `false` allows the sign-in over plain HTTP |
| `OIDC_REQUIRED_ROLE` | `zigbee-admin` | Client role that grants access |
| `MQTT_BROKER` | – | Required. `mqtt://host:1883` or `mqtts://host:8883`; MQTT 5 (Mosquitto 1.6 or newer) |
| `MQTT_USERNAME`, `MQTT_PASSWORD` | – | Login at the broker |
| `MQTT_CLIENT_ID` | random | Must be unique at the broker |
| `TASMOTA_TOPIC` | – | Required. Topic of the bridge, or several separated by commas, see [Several bridges](#several-bridges) |
| `TASMOTA_FULL_TOPIC` | `%prefix%/%topic%/` | `FullTopic` of the bridges |
| `TASMOTA_PREFIXES` | `cmnd,stat,tele` | `Prefix1` to `Prefix3` of the bridges |
| `DATA_DIR` | `/data` | Directory for the files; must be writable. Each bridge has a subdirectory with the name of its topic for `clusters.json`, `groups.json` and `knx.json` |
| `KNX_GATEWAY_URL` | – | Optional. Address of the KNX gateway without `/api/v2`, e.g. `http://knx-gateway:3000`; turns KNX on |
| `KNX_CLIENT_ID`, `KNX_CLIENT_SECRET` | – | OAuth client of the KNX gateway; required with `KNX_GATEWAY_URL` |
| `HTTP_ADDR` | `:8090` | Listen address |
| `BASE_PATH` | – | Path prefix behind a reverse proxy, e.g. `/zigbee` |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `SYSLOG_SERVER` | – | Optional. Syslog server that also gets the log, e.g. `192.0.2.10` or `syslog:514` (UDP), see [Log](#log) |
| `TZ` | `UTC` | Time zone of the log |

The bridge must use the default message format. If one of the `SetOption` 4, 83, 89, 100, 101, 112, 118, 119, 120 or
125 is on, the page says so.

A reverse proxy must not buffer `/events` and needs a read timeout of more than 15 seconds there. `GET /healthz`
answers `200` as long as the program runs, also without the broker.

### Several bridges

```sh
TASMOTA_TOPIC=tasmota_A1B2C3,tasmota_D4E5F6
```

All bridges use the same MQTT broker, `FullTopic` and prefixes. Each has a Zigbee network of its own, so every page shows
one bridge: its devices, groups, map, pairing and commands. A tree next to the page lists
all bridges with their devices and shows what is online or reachable. A bridge in it opens the same kind of page for that
bridge, a device its own page. On narrow screens, the button with the name of the bridge opens the tree; on a phone it is
in the navigation. The addresses then contain the topic (`/bridges/tasmota_A1B2C3/`); others
lead to the first bridge of the list. With one bridge there is neither a tree nor a longer address.

KNX uses one connection for all bridges. One group address can switch devices of several bridges.

- **Update:** older versions kept the files directly in `DATA_DIR`. The first start moves them to the subdirectory of the
  first bridge in the list, so keep the existing bridge in the first place then. To go back to an older version, move them
  back.
- **New topic:** if you change the topic of a bridge, stop the program and rename its subdirectory as well. Otherwise the
  bridge starts without its groups, clusters and KNX links.

### Log

The log goes to the standard output (`docker compose logs`). With `SYSLOG_SERVER` it is also sent to a syslog server such
as the [Phylax Syslog Service](https://github.com/Noschvie/phylax-syslog-service), as RFC 5424 messages over UDP. They
have the host name `tasmota-zigbee-web`, and the part of the program as tag: `knx`, `commands`, `mqtt` or `web`. If the
server runs in a container on the same host, use the address of the host, not `localhost`.

`LOG_LEVEL` applies to both. With `debug`, the tag `knx` shows the way of every telegram on a linked address:

| Message | Meaning |
|---|---|
| `KNX telegram received` | Address, value and its meaning |
| `command for KNX telegram given` | The resulting command for the device, and the milliseconds since the telegram. The device has not confirmed it yet |
| `KNX status sent` | The reported state of the device was sent to KNX |

## Sign-in (Keycloak)

Every page, action and event stream needs a session of a user with the client role `zigbee-admin`. Who has it can use all
functions. `/healthz` and the static files are open. A session lasts 8 hours and is kept in memory: a restart of the
program, also for an update, signs everybody out. As long as the session in Keycloak lasts, signing in again takes one
click. "Sign out" also ends the session in Keycloak. KNX works without a session.

1. **Client:** in the realm, *Clients → Create client*, type *OpenID Connect*, client ID `tasmota-zigbee-web`. *Client
   authentication* on, *Standard flow* on, *Direct access grants* off.
2. **Addresses** of the client, for an application at `https://zigbee.example.org`:
   - Valid redirect URIs: `https://zigbee.example.org/auth/callback`
   - Valid post logout redirect URIs: `https://zigbee.example.org/`
3. **Role:** tab *Roles* of the client, *Create role* `zigbee-admin`. Assign it to the users or to a group (*Role mapping →
   Assign role → Filter by clients*).
4. Keep the client scope `roles`, which is assigned by default: it writes the role into the access token.
5. **`.env`:** the secret is in the tab *Credentials* of the client.

   ```sh
   AUTH_DISABLED=false
   OIDC_ISSUER_URL=https://keycloak.example.org/realms/home
   OIDC_CLIENT_SECRET=<secret>
   OIDC_CALLBACK_URL=https://zigbee.example.org/auth/callback
   ```

6. `docker compose up -d`. The log says `sign-in with Keycloak`, or which variable is wrong.

Without a reverse proxy, the address is e.g. `http://server.example.org:8092`, also in Keycloak, and
`OIDC_COOKIE_SECURE=false` is needed, because browsers do not keep secure cookies from an `http` address. The password is
only entered at Keycloak, but the session cookie then crosses the network unencrypted: do this only in a trusted network,
and use HTTPS for access from outside.

If Keycloak cannot be reached, nobody can sign in, but existing sessions continue. `AUTH_DISABLED=true` and a restart open
the pages again; the other variables can stay.

## How commands work

A command counts as successful when the device reports the new value, not when the bridge accepts it. Until then the
controls are locked, and they always show the last reported value. Without a report within 7 seconds the page says that
the device did not answer. Commands are sent one at a time and never later, after a reconnect.

The bridge reports the clusters of a device only while pairing and on a probe. They are kept in `clusters.json` in
`DATA_DIR`. The page of a device offers the controls that match its clusters and reported values. While the clusters are
unknown, the light type stored in the bridge (`Config` in the answer to `ZbInfo`) or a known model decides whether a lamp
can be dimmed. If a lamp is not recognized, a probe helps. A probe never runs by itself: with
`SetOption110 0`, the default, it also sets up bindings and reporting.

After a start, values that the bridge does not know are read from lamps and switches. "Refresh" on the page of a device
always asks the device itself.

Some devices report more than the connected lamp can do, e.g. a DALI converter with a lamp without color temperature.
"Lamp type" on the page of the device sets what the lamp can do and hides the other controls, also in groups. The bridge
stores the type (`ZbLight`) and also uses it for its Hue and Alexa emulation.

### Attributes

The page of a device lists all values it has reported. The sections "Attributes", "Reporting", "Bindings" and
"Endpoints and clusters" are closed at first; the browser remembers which ones you open. "Read" asks for one attribute; the list offers those that
fit the clusters, others can be entered by number. If a device does not have the attribute, or sleeps, there is no
answer. "Write" sends the value, then reads the attribute again: only the reported value counts. Numbers are entered
in the unit in which they are reported, those of attributes without a name as raw values. The cluster Green Power
(`0x0021`) is not available, because it contains security keys.

### Reporting and bindings

A device sends its values by itself if it has a reporting configuration for the attribute, and a binding that says to
whom. The device keeps both. The bridge usually sets them up while pairing and on a probe (`SetOption110 0`). The page
shows nothing until you press "Read", and forgets it with a restart of the program.

- **Reporting** lists the attributes that fit the clusters of the device, or, while these are unknown, its reported
  values. "Edit" sets the shortest and the longest time between two reports and the smallest change, or switches the
  reports off. Afterwards the configuration is read again: it only counts if the device names the requested values. Some
  devices limit them. A note says if the binding to the bridge is missing.
- **Bindings** lists where the device sends its messages: to the bridge, a group or another device. With a binding
  between a remote control and a lamp or a group, the remote control works directly, also without the bridge. Without a
  binding to the bridge, the bridge does not notice changes made elsewhere, and the status sent to KNX is missing them too.
- Not every device lists its bindings. A binding to a device that the bridge does not know cannot be removed here.
- A battery device only answers while it is awake. Press its button briefly right before; holding it can start pairing.
  If it does not answer, the page says that it is probably asleep. That is no fault: it still sends its own reports.
  Its state is then "Asleep" instead of "Not reachable" until its next message. An empty battery looks the same.

### Groups and scenes

A group is a number that its devices remember. The bridge does not know it. Power, brightness and color temperature are
sent to a group in one Zigbee message, so its devices react at the same time. The command succeeds when all of them have
reported the new value; otherwise the page names those that did not. Devices that the bridge calls not reachable are not
waited for.

A scene is the state of the devices at the moment it is stored. Every device keeps its own part, and restores it when the
scene is recalled. A device that is added later does not have the scene: use "Store again". Devices do not say which scene
is active, and Zigbee has no confirmation for a recall, so the page shows the values that are read afterwards.

The names of groups and scenes, and what the devices reported about them, are kept in `groups.json` in `DATA_DIR`. "Read
from devices" on the page of the groups asks all devices again. It also finds groups and scenes that were made with other
programs; these have no names at first. Devices only answer while they have power, and only lamps, plugs and other devices
that can be switched or dimmed can be added. Of a device with several outputs, one endpoint is used: the first with the
cluster Groups (`0x0004`).

### Map

"Read network" asks the bridge and then every router it finds for its neighbors (`ZbMap`). This never starts by itself.
End devices are not asked, because they have no neighbors to report and may sleep; they appear in the list of their
parent. A router that does not answer within 7 seconds is marked. Commands from the pages go first, but wait for the
device that is being asked.

The signal is a number up to 255. The limits for good (100) and fair (50) are a choice of this program, since
manufacturers measure differently. The map draws the best connection to the bridge according to these signals, and of an
end device the one to its parent. It does not know the routes that messages really take. Routers can list devices that
have left some time ago. The map is not stored and must be read again after a restart.

### KNX

With the [Semantic KNX Gateway](https://github.com/Noschvie/semantic-knx-gateway), KNX group addresses can control a
device and show its state. The page of the device has a panel "KNX" with an address for each function of the
device:

| Function | Data type | Direction |
|---|---|---|
| Switch | 1.001 | from KNX |
| Switch status | 1.001 | to KNX |
| Brightness | 5.001 | from KNX; 0 % switches off, other values switch on |
| Dimming | 3.007 | from KNX; long key press: from the start telegram until the stop telegram |
| Brightness status | 5.001 | to KNX; 0 % while the lamp is off |
| Contact | 1.019 | to KNX; contact of a door or window |
| Housing | 1.005 or 1.019 | to KNX; contact in the housing of a sensor |

"Brightness when switched on" is optional: every telegram that switches on then sets this brightness, also if the lamp is
on already. Without it, the lamp decides, usually for the last brightness. Switching on the pages is not affected.

Dimming moves the brightness evenly, about ten seconds from dark to bright, until the push button sends "stop". Brighter
also switches the lamp on; darker ends at the lowest brightness and does not switch it off. The lamp moves by itself, so a
lost "stop" does no harm: it ends at the limit. The page and the brightness status show the new value after the movement.
Set the push button to dimming with start and stop; step telegrams (like 12.5 %) move the brightness by that step.

Contact and housing are sent as 1 for open and 0 for closed. If the address has the data type 1.009 in ETS, it is the
other way round, as KNX defines it. The bridge does not store contacts: after a start of the program, nothing is sent
until the sensor reports again, and KNX keeps the last value. A change while the program is not running is missed until then.

The fields of the dialog offer the group addresses of the gateway, searchable by name, address and data type. The list
only has addresses whose data type fits or is not known. It is at most one minute old. An address can also be typed.

The OAuth client needs the scopes `read` and `write` in `OAUTH_CLIENTS` of the gateway. Without `write`, telegrams still
control the devices, but no status is sent. All addresses must be part of the ETS project in the gateway.

- Only new telegrams count. Nothing is switched after a start or a reconnect, and telegrams during an interruption are
  lost. If the device is busy, only the last telegram is carried out, and not later than after 10 seconds. Dimming does
  not wait.
- The status is what the device has reported. It is sent when it changes and once after the start, as soon as it is known.
- A status needs an address of its own, so that it can never act as a command. Several devices can follow one command.
- The gateway only allows to follow an address after it has seen a telegram on it. For a new address the first telegram
  is therefore lost; the panel says "Waiting" until then, and follows at the latest 30 seconds after it.
- The gateway does not tell an answer to a read request from a write telegram. Do not set the read flag for objects on
  the command addresses, otherwise such an answer switches the device.
- Groups of devices are not supported yet.
- Do not run another link between the same addresses and devices, e.g. in Node-RED, at the same time.

A link refers to the datapoint in the gateway; the group address is an attribute of it. If an address changes in ETS,
the link follows after the import into the gateway, and the page shows the new address after at most 24 minutes. If the
datapoint is gone, for example after a change to another ETS project, the panel says so, and the address must be chosen again.

The links are kept in `knx.json` in `DATA_DIR`. The names in it are those of the gateway API: `id` is the datapoint in the
gateway and the one that counts. `datapointId`, the ID from the ETS export, is only there for information, and `ga` is the
last known group address:

```json
"switch": { "id": "a0744285-…", "datapointId": "GA-417", "ga": "1/2/3" }
```

The links are deleted when the device is removed here. Files of older versions are converted with the first connection to
the gateway. After that, older versions of the app do not find the links in them; keep a copy if you may want to go back.

### Removing a device

"Remove device" sends `ZbLeave` and then `ZbForget`. The bridge does not report whether the device has really left. One
that was asleep or without power does not get the message and can appear again; wake it up and remove it once more.

## Development

```sh
go test -race ./...
go generate ./...          # after changes to *.templ

# without hardware: MQTT broker with two simulated bridges, tasmota_sim and tasmota_sim2
go run ./e2e/simbridge 127.0.0.1:1883
AUTH_DISABLED=true DATA_DIR=/tmp MQTT_BROKER=127.0.0.1 TASMOTA_TOPIC=tasmota_sim,tasmota_sim2 go run ./cmd/tasmota-zigbee-web

# with sign-in, but without Keycloak: simulated realm; it prints the variables, to use instead of AUTH_DISABLED
go run ./e2e/simkeycloak 127.0.0.1:8081

# without KNX: simulated gateway; it prints the variables, and "1/1/1 true" as input is a telegram
go run ./e2e/simknx 127.0.0.1:3000
```

| Package | Task |
|---|---|
| `internal/tasmota` | Topics, commands and message formats; no other package knows them |
| `internal/mqtt` | Connection to the broker |
| `internal/state` | Last reported state of bridge and devices |
| `internal/commands` | Queue, answers and timeouts; the only way to send a command |
| `internal/knx` | Optional link between devices and KNX group addresses |
| `internal/auth` | Sign-in with Keycloak and sessions |
| `internal/syslog` | Optional copy of the log for a syslog server |
| `internal/files` | Files with clusters, groups and KNX addresses |
| `internal/live`, `internal/web` | Event stream, pages and actions |
| `internal/simbridge`, `internal/simknx`, `internal/simkeycloak` | Simulated bridge, KNX gateway and Keycloak for tests |

### Release

Add notable changes to "Unreleased" in [CHANGELOG.md](CHANGELOG.md) with the pull request. For a release, run *Actions →
Create Release* with the version, e.g. `v2026.12.31`, or `v2026.12.31.1` for a second one on the same day. The workflow
gives the entries the date, commits this to `main`, creates the tag and the GitHub release, and starts the builds of the
Docker images. Only a release sets the image tag `latest`.

### Cleanup of old images

Every build of `main` leaves an image with a `sha-…` tag. To delete the old ones, run *Actions → Cleanup GHCR Images*.
Releases, `latest` and `main` are kept, including their manifests for each platform. Deleted images cannot be pulled
anymore.

## Acknowledgements

The idea for this project comes from [domoticz-tasmota-zigbee](https://github.com/Stefano2021/domoticz-tasmota-zigbee)
by [Stefano2021](https://github.com/Stefano2021), a Domoticz plugin for Tasmota Zigbee bridges. Its web interface
showed how useful such pages are, and inspired the range of functions here. This program is a separate implementation
in Go and does not contain code from the plugin. Thank you, Stefano2021!

## License

[AGPL-3.0-or-later](LICENSE). Structure and design come from the
[Phylax Syslog Viewer](https://github.com/Noschvie/phylax-syslog-service) (commit `cf5f0f3`); the files name their
origin. htmx ([0BSD](internal/web/static/HTMX-LICENSE.txt)) and the Geist fonts
([OFL](internal/web/static/geist-OFL.txt)) are included.
