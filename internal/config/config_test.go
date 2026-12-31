// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package config

import (
	"log/slog"
	"maps"
	"strings"
	"testing"
)

func load(changes map[string]string) (Config, error) {
	env := map[string]string{
		"AUTH_DISABLED": "true",
		"MQTT_BROKER":   "mosquitto",
		"TASMOTA_TOPIC": "tasmota_A1B2C3",
	}
	for name, value := range changes {
		env[name] = value
	}
	return Load(func(name string) (string, bool) {
		value, ok := env[name]
		return value, ok
	})
}

func TestDefaults(t *testing.T) {
	cfg, err := load(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPAddr != ":8090" || cfg.BasePath != "" || cfg.DataDir != "/data" || cfg.LogLevel != slog.LevelInfo || cfg.Location.String() != "UTC" {
		t.Errorf("defaults = %+v", cfg)
	}
	if got := cfg.MQTT.Broker.String(); got != "mqtt://mosquitto:1883" {
		t.Errorf("broker = %s", got)
	}
	if !strings.HasPrefix(cfg.MQTT.ClientID, "tasmota-zigbee-web-") {
		t.Errorf("client id = %s", cfg.MQTT.ClientID)
	}
	if got := cfg.Bridges[0].Command("ZbSend"); len(cfg.Bridges) != 1 || got != "cmnd/tasmota_A1B2C3/ZbSend" {
		t.Errorf("command topic = %s", got)
	}
}

func TestInvalid(t *testing.T) {
	for name, test := range map[string]struct {
		changes map[string]string
		want    string
	}{
		"sign-in not decided":   {map[string]string{"AUTH_DISABLED": ""}, "AUTH_DISABLED=true"},
		"sign-in not a boolean": {map[string]string{"AUTH_DISABLED": "maybe"}, "AUTH_DISABLED must be"},
		"no broker":             {map[string]string{"MQTT_BROKER": ""}, "MQTT_BROKER is required"},
		"websocket broker":      {map[string]string{"MQTT_BROKER": "ws://mosquitto"}, "MQTT_BROKER must be"},
		"credentials in URL":    {map[string]string{"MQTT_BROKER": "mqtt://me:hidden@mosquitto"}, "must not contain credentials"},
		"port":                  {map[string]string{"MQTT_PORT": "70000"}, "MQTT port"},
		"no topic":              {map[string]string{"TASMOTA_TOPIC": ""}, "TASMOTA_TOPIC is required"},
		"wildcard topic":        {map[string]string{"TASMOTA_TOPIC": "+"}, "TASMOTA_TOPIC"},
		"only commas":           {map[string]string{"TASMOTA_TOPIC": " , "}, "TASMOTA_TOPIC is required"},
		"topic twice":           {map[string]string{"TASMOTA_TOPIC": "a,b, a"}, `"a" twice`},
		"one wrong topic":       {map[string]string{"TASMOTA_TOPIC": "a,b c"}, `got "b c"`},
		"topic is a path":       {map[string]string{"TASMOTA_TOPIC": "a,.."}, `got ".."`},
		"full topic":            {map[string]string{"TASMOTA_FULL_TOPIC": "%topic%/x/"}, "TASMOTA_FULL_TOPIC"},
		"prefixes":              {map[string]string{"TASMOTA_PREFIXES": "cmnd,stat"}, "TASMOTA_PREFIXES"},
		"base path":             {map[string]string{"BASE_PATH": "/a/../b"}, "BASE_PATH"},
		"time zone":             {map[string]string{"TZ": "Europe/Nowhere"}, "TZ"},
		"KNX without client":    {map[string]string{"KNX_GATEWAY_URL": "http://knx:3000"}, "KNX_CLIENT_ID and KNX_CLIENT_SECRET are required"},
		"KNX without scheme":    {map[string]string{"KNX_GATEWAY_URL": "knx:3000"}, "KNX_GATEWAY_URL must be"},
		"KNX with credentials":  {map[string]string{"KNX_GATEWAY_URL": "http://me:hidden@knx"}, "must not contain credentials"},
		"syslog port":           {map[string]string{"SYSLOG_SERVER": "syslog:0"}, "SYSLOG_SERVER must be"},
		"syslog URL":            {map[string]string{"SYSLOG_SERVER": "udp://syslog:514"}, "SYSLOG_SERVER must be"},
		"log level":             {map[string]string{"LOG_LEVEL": "loud"}, "LOG_LEVEL"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := load(test.changes)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
			if strings.Contains(err.Error(), "hidden") {
				t.Errorf("error repeats the password: %v", err)
			}
		})
	}
}

func TestSeveralBridges(t *testing.T) {
	cfg, err := load(map[string]string{"TASMOTA_TOPIC": "tasmota_A1B2C3, tasmota_D4E5F6,", "TASMOTA_FULL_TOPIC": "home/%topic%/%prefix%/"})
	if err != nil || len(cfg.Bridges) != 2 {
		t.Fatalf("bridges = %v, %v", cfg.Bridges, err)
	}
	for i, want := range []string{"home/tasmota_A1B2C3/cmnd/ZbSend", "home/tasmota_D4E5F6/cmnd/ZbSend"} {
		if got := cfg.Bridges[i].Command("ZbSend"); got != want {
			t.Errorf("command topic = %s, want %s", got, want)
		}
	}
}

func TestSignIn(t *testing.T) {
	// valid is a complete configuration with the given changes.
	valid := func(changes map[string]string) map[string]string {
		env := map[string]string{"AUTH_DISABLED": "false", "OIDC_ISSUER_URL": "https://id.example/realms/home/", "OIDC_CLIENT_SECRET": "s",
			"OIDC_CALLBACK_URL": "https://home.example/zigbee/auth/callback", "BASE_PATH": "/zigbee"}
		maps.Copy(env, changes)
		return env
	}
	cfg, err := load(valid(nil))
	want := OIDCConfig{IssuerURL: "https://id.example/realms/home", ClientID: "tasmota-zigbee-web", ClientSecret: "s",
		CallbackURL: "https://home.example/zigbee/auth/callback", CookieSecure: true, RequiredRole: "zigbee-admin", BasePath: "/zigbee"}
	if err != nil || cfg.OIDC == nil || *cfg.OIDC != want {
		t.Errorf("OIDC = %+v, %v", cfg.OIDC, err)
	}
	// Switched off explicitly, the other variables may stay.
	if cfg, err := load(valid(map[string]string{"AUTH_DISABLED": "true"})); err != nil || cfg.OIDC != nil {
		t.Errorf("AUTH_DISABLED: %+v, %v", cfg.OIDC, err)
	}
	if _, err := load(valid(map[string]string{"OIDC_CALLBACK_URL": "http://home.example/zigbee/auth/callback", "OIDC_COOKIE_SECURE": "false"})); err != nil {
		t.Errorf("http: %v", err)
	}
	for name, test := range map[string]struct {
		changes map[string]string
		want    string
	}{
		"no issuer":        {map[string]string{"OIDC_ISSUER_URL": ""}, "AUTH_DISABLED=true"},
		"no secret":        {map[string]string{"OIDC_CLIENT_SECRET": ""}, "OIDC_CLIENT_SECRET is required"},
		"no callback":      {map[string]string{"OIDC_CALLBACK_URL": ""}, "OIDC_CALLBACK_URL is required"},
		"issuer":           {map[string]string{"OIDC_ISSUER_URL": "id.example"}, "OIDC_ISSUER_URL must be"},
		"credentials":      {map[string]string{"OIDC_INTERNAL_URL": "http://me:hidden@id"}, "OIDC_INTERNAL_URL must be"},
		"callback path":    {map[string]string{"BASE_PATH": ""}, "must be /auth/callback"},
		"cookie":           {map[string]string{"OIDC_COOKIE_SECURE": "maybe"}, "OIDC_COOKIE_SECURE must be"},
		"cookie over http": {map[string]string{"OIDC_CALLBACK_URL": "http://home.example/zigbee/auth/callback"}, "OIDC_COOKIE_SECURE=false"},
	} {
		if _, err := load(valid(test.changes)); err == nil || !strings.Contains(err.Error(), test.want) || strings.Contains(err.Error(), "hidden") {
			t.Errorf("%s: error = %v, want %q", name, err, test.want)
		}
	}
}

func TestKNXIsOptional(t *testing.T) {
	if cfg, err := load(map[string]string{"KNX_CLIENT_ID": "x"}); err != nil || cfg.KNX != nil {
		t.Errorf("without a gateway: %+v, %v", cfg.KNX, err)
	}
	cfg, err := load(map[string]string{"KNX_GATEWAY_URL": "https://knx.example/", "KNX_CLIENT_ID": "x", "KNX_CLIENT_SECRET": "y"})
	if err != nil || cfg.KNX == nil || cfg.KNX.URL.JoinPath("oauth/access").String() != "https://knx.example/oauth/access" {
		t.Errorf("KNX = %+v, %v", cfg.KNX, err)
	}
}

func TestSyslogServer(t *testing.T) {
	for server, want := range map[string]string{
		"": "", "syslog": "syslog:514", "192.0.2.10": "192.0.2.10:514", "syslog:1514": "syslog:1514",
		"2001:db8::1": "[2001:db8::1]:514", "[2001:db8::1]:1514": "[2001:db8::1]:1514",
	} {
		if cfg, err := load(map[string]string{"SYSLOG_SERVER": server}); err != nil || cfg.SyslogAddress != want {
			t.Errorf("%q = %q, %v; want %q", server, cfg.SyslogAddress, err, want)
		}
	}
}
