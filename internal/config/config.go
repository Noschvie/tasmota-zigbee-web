// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package config reads and checks the configuration from the environment.
//
// The MQTT, OIDC and BASE_PATH parts are taken from the Phylax Syslog Viewer
// (github.com/Noschvie/phylax-syslog-service, viewer/internal/config, commit cf5f0f3).
package config

import (
	"crypto/rand"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// Config is the configuration of the application.
type Config struct {
	// HTTPAddr is the listen address, default ":8090".
	HTTPAddr string
	// BasePath is the path prefix under which a reverse proxy publishes the
	// application (BASE_PATH), e.g. "/zigbee"; empty means the root. It
	// always starts with a slash and never ends with one.
	BasePath string
	// Location is the time zone (TZ) of displayed times.
	Location *time.Location
	LogLevel slog.Level
	// SyslogAddress is host:port of a syslog server that also gets the log;
	// "" without one.
	SyslogAddress string
	// DataDir is the directory of the files, default "/data".
	DataDir string
	MQTT    MQTTConfig
	// Bridges are the MQTT topics of the Zigbee bridges, at least one. Their
	// names are different.
	Bridges []tasmota.Topics
	// KNX is the access to the Semantic KNX Gateway; nil without one.
	KNX *KNXConfig
	// OIDC is the sign-in with Keycloak; nil with AUTH_DISABLED=true.
	OIDC *OIDCConfig
}

// OIDCConfig is the sign-in with Keycloak.
type OIDCConfig struct {
	// IssuerURL is the address of the realm as the browser sees it, e.g.
	// https://keycloak.example.org/realms/home.
	IssuerURL string
	// InternalURL is the same realm as seen from the container; "" if the
	// container reaches IssuerURL.
	InternalURL            string
	ClientID, ClientSecret string
	// CallbackURL is the redirect URI registered in Keycloak; it ends in
	// BasePath + "/auth/callback".
	CallbackURL string
	// CookieSecure limits the cookies to HTTPS.
	CookieSecure bool
	// RequiredRole is the client role of ClientID that grants access.
	RequiredRole string
	BasePath     string
}

// MQTTConfig is the connection to the MQTT broker.
type MQTTConfig struct {
	// Broker is the address with scheme (mqtt or mqtts), host and port.
	Broker   *url.URL
	Username string
	Password string
	// ClientID must be unique per broker; default with a random suffix.
	ClientID string
}

// KNXConfig is the access to the Semantic KNX Gateway.
type KNXConfig struct {
	// URL is the address without the path of the API, e.g. http://knx-gateway:3000.
	URL                    *url.URL
	ClientID, ClientSecret string
}

// Load reads and validates the configuration. lookup is os.LookupEnv in production.
func Load(lookup func(string) (string, bool)) (Config, error) {
	get := func(name, fallback string) string {
		if value, ok := lookup(name); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
		return fallback
	}
	cfg := Config{HTTPAddr: get("HTTP_ADDR", ":8090"), DataDir: get("DATA_DIR", "/data")}

	var err error
	if cfg.BasePath, err = NormalizeBasePath(get("BASE_PATH", "")); err != nil {
		return Config{}, err
	}

	if cfg.OIDC, err = loadOIDC(get, cfg.BasePath); err != nil {
		return Config{}, err
	}

	level := get("LOG_LEVEL", "info")
	switch strings.ToLower(level) {
	case "debug", "info", "warn", "error":
		_ = cfg.LogLevel.UnmarshalText([]byte(level))
	default:
		return Config{}, fmt.Errorf("LOG_LEVEL must be debug, info, warn or error, got %q", level)
	}

	if cfg.SyslogAddress, err = syslogAddress(get("SYSLOG_SERVER", "")); err != nil {
		return Config{}, err
	}

	if cfg.MQTT, err = loadMQTT(get); err != nil {
		return Config{}, err
	}

	if cfg.Bridges, err = loadBridges(get); err != nil {
		return Config{}, err
	}

	if cfg.KNX, err = loadKNX(get); err != nil {
		return Config{}, err
	}

	// The binary embeds the time zone database (time/tzdata), so every IANA
	// name works in the distroless image. An unknown name is an error instead
	// of a silent fallback to UTC.
	tz := get("TZ", "UTC")
	if cfg.Location, err = time.LoadLocation(tz); err != nil {
		return Config{}, fmt.Errorf("TZ %q is not a known time zone: %w", tz, err)
	}
	return cfg, nil
}

// loadBridges reads the comma-separated topics of the bridges. FullTopic and
// the prefixes are the same for all of them.
func loadBridges(get func(name, fallback string) string) ([]tasmota.Topics, error) {
	var bridges []tasmota.Topics
	for topic := range strings.SplitSeq(get("TASMOTA_TOPIC", ""), ",") {
		if topic = strings.TrimSpace(topic); topic == "" {
			continue
		}
		topics, err := tasmota.NewTopics(topic,
			get("TASMOTA_FULL_TOPIC", tasmota.DefaultFullTopic),
			get("TASMOTA_PREFIXES", tasmota.DefaultPrefixes))
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(bridges, func(b tasmota.Topics) bool { return b.Name() == topic }) {
			return nil, fmt.Errorf("TASMOTA_TOPIC contains %q twice", topic)
		}
		bridges = append(bridges, topics)
	}
	if len(bridges) == 0 {
		return nil, fmt.Errorf("TASMOTA_TOPIC is required: the MQTT topic of the Zigbee bridge, e.g. tasmota_A1B2C3, or several separated by commas")
	}
	return bridges, nil
}

// loadOIDC returns nil if the sign-in is switched off. This application
// controls devices, so running without sign-in needs AUTH_DISABLED=true; a
// missing issuer alone is an error. AUTH_DISABLED=true wins over the OIDC
// variables, so that they can stay while the sign-in is off.
func loadOIDC(get func(name, fallback string) string, basePath string) (*OIDCConfig, error) {
	disabled, err := strconv.ParseBool(get("AUTH_DISABLED", "false"))
	if err != nil {
		return nil, fmt.Errorf("AUTH_DISABLED must be true or false, got %q", get("AUTH_DISABLED", ""))
	}
	if disabled {
		return nil, nil
	}
	cfg := OIDCConfig{
		IssuerURL:    strings.TrimRight(get("OIDC_ISSUER_URL", ""), "/"),
		InternalURL:  strings.TrimRight(get("OIDC_INTERNAL_URL", ""), "/"),
		ClientID:     get("OIDC_CLIENT_ID", "tasmota-zigbee-web"),
		ClientSecret: get("OIDC_CLIENT_SECRET", ""),
		CallbackURL:  get("OIDC_CALLBACK_URL", ""),
		RequiredRole: get("OIDC_REQUIRED_ROLE", "zigbee-admin"),
		BasePath:     basePath,
	}
	if cfg.IssuerURL == "" {
		return nil, fmt.Errorf("OIDC_ISSUER_URL is required for the sign-in with Keycloak; to run without sign-in in a trusted network, where everyone who reaches the port can switch the devices, set AUTH_DISABLED=true")
	}
	if cfg.ClientSecret == "" {
		return nil, fmt.Errorf("OIDC_CLIENT_SECRET is required with OIDC_ISSUER_URL")
	}
	callbackPath := basePath + "/auth/callback"
	if cfg.CallbackURL == "" {
		return nil, fmt.Errorf("OIDC_CALLBACK_URL is required with OIDC_ISSUER_URL: the address of this application in the browser and %s", callbackPath)
	}
	// The values are not repeated in the errors: they could contain a password.
	for _, address := range []struct{ name, value string }{
		{"OIDC_ISSUER_URL", cfg.IssuerURL}, {"OIDC_INTERNAL_URL", cfg.InternalURL}, {"OIDC_CALLBACK_URL", cfg.CallbackURL},
	} {
		if address.value == "" {
			continue
		}
		u, err := url.Parse(address.value)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, fmt.Errorf("%s must be an http(s) URL without credentials and query", address.name)
		}
	}
	// A wrong path or scheme would only show up as a failed sign-in.
	callback, _ := url.Parse(cfg.CallbackURL)
	if callback.Path != callbackPath {
		return nil, fmt.Errorf("the path of OIDC_CALLBACK_URL must be %s (BASE_PATH and /auth/callback), got %q", callbackPath, callback.Path)
	}
	if cfg.CookieSecure, err = strconv.ParseBool(get("OIDC_COOKIE_SECURE", "true")); err != nil {
		return nil, fmt.Errorf("OIDC_COOKIE_SECURE must be true or false, got %q", get("OIDC_COOKIE_SECURE", ""))
	}
	if cfg.CookieSecure && callback.Scheme == "http" {
		return nil, fmt.Errorf("OIDC_CALLBACK_URL uses http, but browsers only keep the session cookie over HTTPS: use https, or OIDC_COOKIE_SECURE=false in a trusted network")
	}
	return &cfg, nil
}

// syslogAddress accepts a host name or address, with or without a port.
func syslogAddress(server string) (string, error) {
	if server == "" {
		return "", nil
	}
	host, port, err := net.SplitHostPort(server)
	if err != nil { // no port
		host, port = strings.Trim(server, "[]"), "514"
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 || host == "" || strings.ContainsAny(host, "/ ") ||
		strings.Contains(host, ":") && net.ParseIP(host) == nil {
		return "", fmt.Errorf("SYSLOG_SERVER must be a host name or address like 192.0.2.10 or syslog:514, got %q", server)
	}
	return net.JoinHostPort(host, port), nil
}

// loadMQTT accepts a host name or address in MQTT_BROKER (with MQTT_PORT) or
// a URL, mqtt://host[:port] or mqtts://host[:port].
func loadMQTT(get func(name, fallback string) string) (MQTTConfig, error) {
	broker := get("MQTT_BROKER", "")
	if broker == "" {
		return MQTTConfig{}, fmt.Errorf("MQTT_BROKER is required, e.g. mqtt://mosquitto:1883")
	}
	if !strings.Contains(broker, "://") {
		if strings.Count(broker, ":") > 1 && !strings.HasPrefix(broker, "[") {
			broker = "[" + broker + "]" // IPv6 address
		}
		broker = "mqtt://" + broker
	}
	// The value is not repeated in the errors: it could contain a password.
	u, err := url.Parse(broker)
	if err != nil || (u.Scheme != "mqtt" && u.Scheme != "mqtts") || u.Hostname() == "" ||
		strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return MQTTConfig{}, fmt.Errorf("MQTT_BROKER must be a host name or a URL like mqtt://host:1883 or mqtts://host:8883")
	}
	if u.User != nil {
		return MQTTConfig{}, fmt.Errorf("MQTT_BROKER must not contain credentials, use MQTT_USERNAME and MQTT_PASSWORD")
	}
	port := u.Port()
	if port == "" {
		fallback := "1883"
		if u.Scheme == "mqtts" {
			fallback = "8883"
		}
		port = get("MQTT_PORT", fallback)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return MQTTConfig{}, fmt.Errorf("MQTT port must be between 1 and 65535, got %q", port)
	}
	return MQTTConfig{
		Broker:   &url.URL{Scheme: u.Scheme, Host: net.JoinHostPort(u.Hostname(), port)},
		Username: get("MQTT_USERNAME", ""),
		Password: get("MQTT_PASSWORD", ""),
		ClientID: get("MQTT_CLIENT_ID", "tasmota-zigbee-web-"+rand.Text()[:8]),
	}, nil
}

// loadKNX returns nil without KNX_GATEWAY_URL: the KNX module is optional.
func loadKNX(get func(name, fallback string) string) (*KNXConfig, error) {
	address, id, secret := get("KNX_GATEWAY_URL", ""), get("KNX_CLIENT_ID", ""), get("KNX_CLIENT_SECRET", "")
	if address == "" {
		return nil, nil
	}
	// The value is not repeated in the errors: it could contain a password.
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("KNX_GATEWAY_URL must be a URL like http://knx-gateway:3000, without /api/v2")
	}
	if u.User != nil {
		return nil, fmt.Errorf("KNX_GATEWAY_URL must not contain credentials, use KNX_CLIENT_ID and KNX_CLIENT_SECRET")
	}
	if id == "" || secret == "" {
		return nil, fmt.Errorf("KNX_CLIENT_ID and KNX_CLIENT_SECRET are required with KNX_GATEWAY_URL")
	}
	return &KNXConfig{URL: u, ClientID: id, ClientSecret: secret}, nil
}

// NormalizeBasePath checks BASE_PATH and returns it with a leading slash and
// without a trailing slash; "" and "/" mean the root and return "". Only
// plain path segments are allowed (letters, digits, "-", "_", ".", "~"), so
// the value can be used in URLs and route patterns as is.
func NormalizeBasePath(value string) (string, error) {
	trimmed := strings.Trim(strings.TrimSpace(value), "/")
	if trimmed == "" {
		return "", nil
	}
	for segment := range strings.SplitSeq(trimmed, "/") {
		if segment == "" || segment == "." || segment == ".." || strings.TrimLeft(segment,
			"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.~") != "" {
			return "", fmt.Errorf("BASE_PATH must be a path like /zigbee (letters, digits, - _ . ~ and single slashes), got %q", value)
		}
	}
	return "/" + trimmed, nil
}

// FromEnvironment loads the configuration from the process environment.
func FromEnvironment() (Config, error) {
	return Load(os.LookupEnv)
}
