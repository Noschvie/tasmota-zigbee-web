// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package tasmota

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Command is a command for the bridge; the topic is Topics.Command(Name).
type Command struct {
	Name    string
	Payload string
}

// Power is what to do with the power of a device.
type Power string

const (
	PowerOn     Power = "on"
	PowerOff    Power = "off"
	PowerToggle Power = "toggle"
)

// ParsePower accepts on, off and toggle.
func ParsePower(s string) (Power, bool) {
	power := Power(s)
	return power, slices.Contains([]Power{PowerOn, PowerOff, PowerToggle}, power)
}

// SendPower switches the device with the given short address.
func SendPower(short string, power Power) Command {
	payload, err := json.Marshal(struct {
		Device string
		Send   map[string]Power
	}{short, map[string]Power{"Power": power}})
	if err != nil {
		panic(err) // strings only
	}
	return Command{Name: "ZbSend", Payload: string(payload)}
}

// ListDevices asks for the short addresses and names of all devices.
func ListDevices() Command { return Command{Name: "ZbStatus1"} }

// DeviceInfo asks for the last known state of a device; the bridge answers
// from its memory without a Zigbee message.
func DeviceInfo(short string) Command { return Command{Name: "ZbInfo", Payload: short} }

// formatOptions change topics or message formats. Only the default 0 (off) is supported.
var formatOptions = []int{4, 83, 89, 100, 101, 112, 118, 119, 120, 125}

// FormatOptions are the queries of the options that must be off.
func FormatOptions() []Command {
	commands := make([]Command, len(formatOptions))
	for i, option := range formatOptions {
		commands[i] = Command{Name: fmt.Sprintf("SetOption%d", option)}
	}
	return commands
}

// OptionOn reads the answer to an option query.
func OptionOn(answer string) bool { return strings.EqualFold(answer, "ON") || answer == "1" }

// UnknownCommand is the key and answer for a command the firmware does not know.
func (m Message) UnknownCommand() bool {
	return m.Results["Command"] == "Unknown" || m.Results["Command"] == "Error"
}
