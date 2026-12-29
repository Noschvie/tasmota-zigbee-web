// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package tasmota

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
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
	// Announced is a device that joined or came back (ZbState).
	Announced *DeviceReport
}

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
	Power        *bool
	LinkQuality  *int
	Reachable    *bool
}

var (
	shortAddress = regexp.MustCompile(`^0x[0-9A-F]{4}$`)
	ieeeAddress  = regexp.MustCompile(`^0x[0-9A-F]{16}$`)
)

// ValidIEEE reports whether s is an IEEE address as used for device ids.
func ValidIEEE(s string) bool { return ieeeAddress.MatchString(s) }

// normalize returns an address as "0x" and upper case digits, or "" if it is none.
func normalize(address string, format *regexp.Regexp) string {
	if len(address) > 2 && (address[:2] == "0x" || address[:2] == "0X") {
		address = "0x" + strings.ToUpper(address[2:])
	}
	if !format.MatchString(address) || strings.Trim(address, "0x") == "" {
		return ""
	}
	return address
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
			var state struct{ IEEEAddr, ShortAddr string }
			if json.Unmarshal(raw, &state) == nil {
				report := DeviceReport{
					ShortAddress: normalize(state.ShortAddr, shortAddress),
					IEEEAddress:  normalize(state.IEEEAddr, ieeeAddress),
				}
				if report.ShortAddress != "" && report.IEEEAddress != "" {
					message.Announced = &report
				}
			}
		}
	}
	return message, nil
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
			LinkQuality:  parseLinkQuality(fields["LinkQuality"]),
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

// parseLinkQuality returns nil for 255, which Zigbee uses for "unknown".
func parseLinkQuality(raw json.RawMessage) *int {
	var value *int
	if raw == nil || json.Unmarshal(raw, &value) != nil || value == nil || *value < 0 || *value > 254 {
		return nil
	}
	return value
}
