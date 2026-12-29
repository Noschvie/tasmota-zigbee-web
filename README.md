# tasmota-zigbee-web

Web interface for the Zigbee devices of a Tasmota bridge, e.g. a SONOFF Zigbee Bridge Pro. It needs neither
Domoticz nor MQTT over WebSocket: one Go program talks to the MQTT broker and serves the pages.

**Status: phase 1.** The page lists the devices, follows their state live and switches them on and off. Sign-in with
Keycloak, dimmer, color temperature, renaming and pairing follow. Until the sign-in exists, run it **only in a trusted
network**.

## Start

1. Create a dedicated MQTT user, e.g. `mosquitto_passwd <password file> tasmota-zigbee-web`, and reload Mosquitto. Its
   listener stays as it is.
2. `cp .env.example .env`, then set `MQTT_BROKER`, `MQTT_PASSWORD` and `TASMOTA_TOPIC`.
3. `docker compose up -d --build`, then open `http://<host>:8092/`.

If Mosquitto runs in a container, both need a common Docker network (see the end of `docker-compose.yml`).

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `AUTH_DISABLED` | `false` | Must be `true`: confirms the operation without sign-in |
| `MQTT_BROKER` | – | Required. `mqtt://host:1883` or `mqtts://host:8883`; MQTT 5 (Mosquitto 1.6 or newer) |
| `MQTT_USERNAME`, `MQTT_PASSWORD` | – | Login at the broker |
| `MQTT_CLIENT_ID` | random | Must be unique at the broker |
| `TASMOTA_TOPIC` | – | Required. Topic of the bridge |
| `TASMOTA_FULL_TOPIC` | `%prefix%/%topic%/` | `FullTopic` of the bridge |
| `TASMOTA_PREFIXES` | `cmnd,stat,tele` | `Prefix1` to `Prefix3` of the bridge |
| `HTTP_ADDR` | `:8090` | Listen address |
| `BASE_PATH` | – | Path prefix behind a reverse proxy, e.g. `/zigbee` |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `TZ` | `UTC` | Time zone of the log |

The bridge must use the default message format. If one of the `SetOption` 4, 83, 89, 100, 101, 112, 118, 119, 120 or
125 is on, the page says so.

A reverse proxy must not buffer `/events` and needs a read timeout of more than 15 seconds there. `GET /healthz`
answers `200` as long as the program runs, also without the broker.

## How switching works

A command counts as successful when the device reports the new value, not when the bridge accepts it. Until then the
buttons are locked, and they always show the last reported value. Without a report within 7 seconds the page says that
the device did not answer. Commands are sent one at a time and never later, after a reconnect.

## Development

```sh
go test -race ./...
go generate ./...          # after changes to *.templ

# without hardware: MQTT broker with a simulated bridge
go run ./e2e/simbridge 127.0.0.1:1883
AUTH_DISABLED=true MQTT_BROKER=127.0.0.1 TASMOTA_TOPIC=tasmota_sim go run ./cmd/tasmota-zigbee-web
```

| Package | Task |
|---|---|
| `internal/tasmota` | Topics, commands and message formats; no other package knows them |
| `internal/mqtt` | Connection to the broker |
| `internal/state` | Last reported state of bridge and devices |
| `internal/commands` | Queue, answers and timeouts; the only way to send a command |
| `internal/live`, `internal/web` | Event stream, pages and actions |
| `internal/simbridge` | Simulated bridge for tests |

## License

[AGPL-3.0-or-later](LICENSE). Structure and design come from the
[Phylax Syslog Viewer](https://github.com/Noschvie/phylax-syslog-service) (commit `cf5f0f3`); the files name their
origin. htmx ([0BSD](internal/web/static/HTMX-LICENSE.txt)) and the Geist fonts
([OFL](internal/web/static/geist-OFL.txt)) are included.
