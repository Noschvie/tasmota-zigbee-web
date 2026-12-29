// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package tasmota

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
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
	return zbSend(short, "Send", "Power", power)
}

// SendDimmer sets the brightness in percent.
func SendDimmer(short string, percent int) Command {
	return zbSend(short, "Send", "Dimmer", DimmerRaw(percent))
}

// SendCT sets the color temperature in mired.
func SendCT(short string, mired int) Command { return zbSend(short, "Send", "CT", mired) }

// Read asks a device for the current value of an attribute, e.g. "Power".
func Read(short, attribute string) Command { return zbSend(short, "Read", attribute, true) }

func zbSend(short, action, attribute string, value any) Command {
	return zbSendFields(map[string]any{"Device": short, action: map[string]any{attribute: value}})
}

func zbSendFields(fields map[string]any) Command {
	var payload strings.Builder
	encoder := json.NewEncoder(&payload)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(fields); err != nil {
		panic(err) // strings, numbers and booleans only
	}
	return Command{Name: "ZbSend", Payload: strings.TrimSpace(payload.String())}
}

// maxDimmer is the highest brightness; 255 means unknown.
const maxDimmer = 254

// DimmerRaw converts percent to the value Tasmota uses.
func DimmerRaw(percent int) int { return (percent*maxDimmer + 50) / 100 }

// DimmerPercent converts a reported brightness to percent. The lowest levels
// are shown as 1, because 0 means off.
func DimmerPercent(raw int) int {
	if raw <= 0 {
		return 0
	}
	return max(1, (raw*100+maxDimmer/2)/maxDimmer)
}

// Limits of the color temperature in mired (10000 K to 1000 K). Devices
// support less and choose the nearest value they have.
const (
	MinCT = 100
	MaxCT = 1000
)

// MaxNameLength is the length in bytes to which Tasmota cuts device names.
const MaxNameLength = 32

// CheckName explains why a device cannot have a name. The comma separates the
// parameters of ZbName.
func CheckName(name string) error {
	switch {
	case strings.TrimSpace(name) == "":
		return errors.New("the name must not be empty")
	case name != strings.TrimSpace(name):
		return errors.New("the name must not start or end with a space")
	case len(name) > MaxNameLength:
		return fmt.Errorf("the name must not be longer than %d characters (umlauts count twice)", MaxNameLength)
	case strings.Contains(name, ","):
		return errors.New("the name must not contain a comma")
	case !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl):
		return errors.New("the name contains invalid characters")
	}
	return nil
}

// SetName stores the name of a device in the bridge; check it with CheckName first.
func SetName(short, name string) Command {
	return Command{Name: "ZbName", Payload: short + "," + name}
}

// Probe asks a device for its endpoints and clusters. With SetOption110 0
// (the default) Tasmota also sets up bindings and reporting.
func Probe(short string) Command { return Command{Name: "ZbProbe", Payload: short} }

// Leave asks a device to leave the network. A device that sleeps does not get
// the message, and the bridge does not report whether it has left.
func Leave(short string) Command { return Command{Name: "ZbLeave", Payload: short} }

// Forget removes a device from the list of the bridge.
func Forget(short string) Command { return Command{Name: "ZbForget", Payload: short} }

// PermitJoinDuration is how long the bridge accepts new devices.
const PermitJoinDuration = 60 * time.Second

// PermitJoin opens the network for new devices, or closes it.
func PermitJoin(open bool) Command {
	if open {
		return Command{Name: "ZbPermitJoin", Payload: "1"}
	}
	return Command{Name: "ZbPermitJoin", Payload: "0"}
}

// EndpointGreenPower is a fixed endpoint of Zigbee 3.0 devices for Green
// Power. It has no functions to control.
const EndpointGreenPower = 242

// DeviceName asks for the name the bridge has in its own configuration, which
// is not the topic. The key of the answer is the command name.
func DeviceName() Command { return Command{Name: "DeviceName"} }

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

// NoReadback is the query of the option that keeps the bridge from asking a
// device for its new value after a command.
func NoReadback() Command { return Command{Name: "SetOption116"} }

// OptionOn reads the answer to an option query.
func OptionOn(answer string) bool { return strings.EqualFold(answer, "ON") || answer == "1" }

// UnknownCommand is the key and answer for a command the firmware does not know.
func (m Message) UnknownCommand() bool {
	return m.Results["Command"] == "Unknown" || m.Results["Command"] == "Error"
}
