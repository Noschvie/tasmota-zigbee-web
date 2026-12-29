// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package tasmota

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Message is one received MQTT message, reduced to what the application
// uses. Everything else is dropped while parsing, in particular the Zigbee
// network key in the answer to ZbConfig (KeyL, KeyH).
type Message struct {
	Kind Kind
	// LWT is the last will: "Online" or "Offline"; empty for other messages.
	LWT string
	// Results are the plain text or number answers by command name, e.g.
	// "ZbSend": "Done" or "SetOption83": "OFF".
	Results map[string]string
	// DeviceList is the answer to ZbStatus1; nil if the message is none.
	DeviceList []DeviceRef
	// Info are devices from ZbInfo.
	Info []DeviceReport
	// Received are attributes reported by devices (ZbReceived).
	Received []DeviceReport
	// Renamed is the answer to ZbName with the stored name.
	Renamed *DeviceRef
	// Announced is a device that joined or came back (ZbState).
	Announced *DeviceReport
	// ActiveEndpoints is the first answer to ZbProbe; nil if the message is
	// none. Tasmota does not say which device it belongs to.
	ActiveEndpoints []int
	// Clusters are the clusters of one endpoint (ZbProbe and pairing).
	Clusters *ClusterReport
	// PermitJoin says whether new devices can join now (ZbState).
	PermitJoin *bool
}

// ClusterReport lists the clusters of one endpoint of a device.
type ClusterReport struct {
	ShortAddress string
	Endpoint     int
	Input        []string // "0x0006"
	Output       []string
}

// Status codes of ZbState.
const (
	statePairingClosed   = 20
	statePairingOpen     = 21
	stateActiveEndpoints = 32
	stateClusters        = 33
)

// DeviceRef is an entry of the device list.
type DeviceRef struct {
	ShortAddress string
	Name         string
}

// DeviceReport is what a message says about a device. Nil and empty values
// were not in the message.
type DeviceReport struct {
	ShortAddress string // "0xE1A7"
	IEEEAddress  string // "0x000D6F00AABBCCDD"
	Name         string
	Model        string
	Manufacturer string
	Endpoints    []int
	Power        *bool
	Dimmer       *int // 0 to 254, see DimmerPercent
	CT           *int // color temperature in mired
	LinkQuality  *int
	Reachable    *bool
	// Light is the light type the bridge has stored: 0 on/off, 1 dimmable,
	// 2 white with color temperature, 3 to 5 color.
	Light *int
}

var (
	shortAddress = regexp.MustCompile(`^0x[0-9A-F]{4}$`)
	ieeeAddress  = regexp.MustCompile(`^0x[0-9A-F]{16}$`)
	clusterID    = regexp.MustCompile(`^0x[0-9A-F]{4}$`)
	lightConfig  = regexp.MustCompile(`^L[0-9A-F]{2}\.([0-5])$`)
)

// ValidIEEE reports whether s is an IEEE address as used for device ids.
func ValidIEEE(s string) bool { return ieeeAddress.MatchString(s) }

// normalize returns an address as "0x" and upper case digits, or "" if it is none.
func normalize(address string, format *regexp.Regexp) string {
	if address = upperHex(address); !format.MatchString(address) || strings.Trim(address, "0x") == "" {
		return ""
	}
	return address
}

func upperHex(s string) string {
	if len(s) > 2 && (s[:2] == "0x" || s[:2] == "0X") {
		return "0x" + strings.ToUpper(s[2:])
	}
	return s
}

// Parse reads a message. The error describes the problem without repeating
// the payload, which can contain the network key.
func (t Topics) Parse(topic string, payload []byte) (Message, error) {
	kind, rest := t.Split(topic)
	message := Message{Kind: kind}
	if kind == Unknown {
		return message, fmt.Errorf("not a topic of this bridge")
	}
	if kind == Tele && rest == "LWT" {
		if text := string(payload); text == "Online" || text == "Offline" {
			message.LWT = text
		}
		return message, nil
	}
	if payload = bytes.TrimSpace(payload); len(payload) == 0 || payload[0] != '{' {
		return message, nil // not JSON, e.g. stat/…/POWER
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return message, fmt.Errorf("invalid JSON (%d bytes)", len(payload))
	}
	for name, raw := range fields {
		if text, ok := scalar(raw); ok {
			if message.Results == nil {
				message.Results = map[string]string{}
			}
			message.Results[name] = text
			continue
		}
		switch name {
		case "ZbStatus1":
			message.DeviceList = parseDeviceList(raw)
		case "ZbInfo":
			message.Info = parseDevices(raw)
		case "ZbReceived":
			message.Received = parseDevices(raw)
		case "ZbState":
			parseState(raw, &message)
		default:
			// {"0x2916":{"Name":"Desk"}}
			var answer struct{ Name *string }
			if short := normalize(name, shortAddress); short != "" && json.Unmarshal(raw, &answer) == nil && answer.Name != nil {
				message.Renamed = &DeviceRef{ShortAddress: short, Name: *answer.Name}
			}
		}
	}
	return message, nil
}

// parseState reads ZbState: pairing, joining devices and the answers to ZbProbe.
func parseState(raw json.RawMessage, message *Message) {
	var state struct {
		Status                      int
		IEEEAddr, ShortAddr, Device string
		ActiveEndpoints             []json.RawMessage
		Endpoint                    json.RawMessage
		InClusters, OutClusters     []string
	}
	if json.Unmarshal(raw, &state) != nil {
		return
	}
	switch state.Status {
	case statePairingClosed, statePairingOpen:
		open := state.Status == statePairingOpen
		message.PermitJoin = &open
	case stateActiveEndpoints:
		message.ActiveEndpoints = parseEndpoints(state.ActiveEndpoints)
	case stateClusters:
		endpoint, ok := parseEndpoint(state.Endpoint)
		if short := normalize(state.Device, shortAddress); ok && short != "" {
			message.Clusters = &ClusterReport{ShortAddress: short, Endpoint: endpoint,
				Input: parseClusters(state.InClusters), Output: parseClusters(state.OutClusters)}
		}
	}
	report := DeviceReport{
		ShortAddress: normalize(state.ShortAddr, shortAddress),
		IEEEAddress:  normalize(state.IEEEAddr, ieeeAddress),
	}
	if report.ShortAddress != "" && report.IEEEAddress != "" {
		message.Announced = &report
	}
}

// parseEndpoint accepts 15 as well as "0x0F": Tasmota uses both.
func parseEndpoint(raw json.RawMessage) (int, bool) {
	text, ok := scalar(raw)
	if !ok {
		return 0, false
	}
	endpoint, err := strconv.ParseUint(text, 0, 8)
	return int(endpoint), err == nil && endpoint > 0
}

// parseEndpoints never returns nil, so that an empty list is a list.
func parseEndpoints(raw []json.RawMessage) []int {
	endpoints := []int{}
	for _, entry := range raw {
		if endpoint, ok := parseEndpoint(entry); ok && !slices.Contains(endpoints, endpoint) {
			endpoints = append(endpoints, endpoint)
		}
	}
	return endpoints
}

func parseClusters(ids []string) []string {
	clusters := []string{}
	for _, id := range ids {
		if id = upperHex(id); clusterID.MatchString(id) {
			clusters = append(clusters, id)
		}
	}
	return clusters
}

// scalar returns strings, numbers and booleans as text.
func scalar(raw json.RawMessage) (string, bool) {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return "", false
	}
	switch v := value.(type) {
	case string:
		return v, true
	case json.Number:
		return v.String(), true
	case bool:
		return strconv.FormatBool(v), true
	}
	return "", false
}

func parseDeviceList(raw json.RawMessage) []DeviceRef {
	var entries []struct{ Device, Name string }
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	list := []DeviceRef{} // not nil: a bridge without devices answers []
	for _, entry := range entries {
		if short := normalize(entry.Device, shortAddress); short != "" {
			list = append(list, DeviceRef{ShortAddress: short, Name: entry.Name})
		}
	}
	return list
}

// parseDevices reads {"0xE1A7":{"Device":"0xE1A7",…}}. The address is taken
// from "Device"; the key can be the device name (SetOption83).
func parseDevices(raw json.RawMessage) []DeviceReport {
	var entries map[string]map[string]json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	var reports []DeviceReport
	for key, fields := range entries {
		text := func(name string) string {
			var s string
			_ = json.Unmarshal(fields[name], &s)
			return s
		}
		report := DeviceReport{
			ShortAddress: normalize(text("Device"), shortAddress),
			IEEEAddress:  normalize(text("IEEEAddr"), ieeeAddress),
			Name:         text("Name"),
			Model:        text("ModelId"),
			Manufacturer: text("Manufacturer"),
			Power:        parsePower(fields["Power"]),
			Dimmer:       parseNumber(fields["Dimmer"], maxDimmer),
			CT:           parseNumber(fields["CT"], 65534),
			LinkQuality:  parseNumber(fields["LinkQuality"], 254),
		}
		var config []string
		if json.Unmarshal(fields["Config"], &config) == nil {
			report.Light = parseLight(config)
		}
		var endpoints []json.RawMessage
		if json.Unmarshal(fields["Endpoints"], &endpoints) == nil {
			report.Endpoints = parseEndpoints(endpoints)
		}
		if report.ShortAddress == "" {
			report.ShortAddress = normalize(key, shortAddress)
		}
		if report.ShortAddress == "" {
			continue
		}
		var reachable bool
		if fields["Reachable"] != nil && json.Unmarshal(fields["Reachable"], &reachable) == nil {
			report.Reachable = &reachable
		}
		reports = append(reports, report)
	}
	return reports
}

// parseLight finds the light type in the "Config" of ZbInfo, e.g. 2 in
// ["O01","L01.2"] (endpoint 1). Of several lights the highest type counts.
func parseLight(config []string) *int {
	var light *int
	for _, entry := range config {
		if match := lightConfig.FindStringSubmatch(entry); match != nil {
			if value := int(match[1][0] - '0'); light == nil || value > *light {
				light = &value
			}
		}
	}
	return light
}

// parsePower accepts 0 and 1 as well as false and true: Tasmota uses both.
func parsePower(raw json.RawMessage) *bool {
	var on bool
	switch string(bytes.TrimSpace(raw)) {
	case "1", "true":
		on = true
	case "0", "false":
	default:
		return nil
	}
	return &on
}

// parseNumber returns nil for values above limit: Zigbee uses the highest
// value of a type (255 or 65535) for "unknown".
func parseNumber(raw json.RawMessage, limit int) *int {
	var value *int
	if raw == nil || json.Unmarshal(raw, &value) != nil || value == nil || *value < 0 || *value > limit {
		return nil
	}
	return value
}
