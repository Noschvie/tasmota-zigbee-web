// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package knx connects Zigbee devices with KNX group addresses through the
// Semantic KNX Gateway (github.com/Noschvie/semantic-knx-gateway): telegrams
// switch and dim the devices, and their reported state goes back to the bus.
package knx

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Link holds the group addresses of a device ("1/2/3"); "" is not used.
type Link struct {
	Switch           string `json:"switch,omitempty"`           // DPT 1, from the bus
	SwitchStatus     string `json:"switchStatus,omitempty"`     // DPT 1, to the bus
	Brightness       string `json:"brightness,omitempty"`       // DPT 5.001, from the bus
	BrightnessStatus string `json:"brightnessStatus,omitempty"` // DPT 5.001, to the bus
	// OnBrightness is the brightness in percent that a telegram to switch on
	// sets; 0 leaves it to the device.
	OnBrightness int `json:"onBrightness,omitempty"`
}

// Links are the links by IEEE address of the device.
type Links map[string]Link

func (l Link) commands() []string { return used(l.Switch, l.Brightness) }
func (l Link) status() []string   { return used(l.SwitchStatus, l.BrightnessStatus) }
func (l Link) all() []string      { return slices.Concat(l.commands(), l.status()) }

func used(addresses ...string) []string {
	return slices.DeleteFunc(addresses, func(a string) bool { return a == "" })
}

var addressRe = regexp.MustCompile(`^(\d{1,2})/(\d)/(\d{1,3})$`)

// parseAddress checks a group address with three levels, as the gateway uses
// it, and returns it without leading zeros.
func parseAddress(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", nil
	}
	if m := addressRe.FindStringSubmatch(text); m != nil {
		main, _ := strconv.Atoi(m[1])
		middle, _ := strconv.Atoi(m[2])
		sub, _ := strconv.Atoi(m[3])
		if main <= 31 && middle <= 7 && sub <= 255 && main+middle+sub > 0 {
			return fmt.Sprintf("%d/%d/%d", main, middle, sub), nil
		}
	}
	return "", fmt.Errorf("%q is not a group address like 1/2/3", text)
}

// normalize checks the addresses of a link.
func (l Link) normalize() (Link, error) {
	for _, address := range []*string{&l.Switch, &l.SwitchStatus, &l.Brightness, &l.BrightnessStatus} {
		var err error
		if *address, err = parseAddress(*address); err != nil {
			return Link{}, err
		}
	}
	if l.OnBrightness < 0 || l.OnBrightness > 100 {
		return Link{}, fmt.Errorf("the brightness when switched on must be between 1 and 100 percent")
	}
	if l.OnBrightness > 0 && l.Switch == "" {
		return Link{}, fmt.Errorf("the brightness when switched on needs a group address for switching")
	}
	all := l.all()
	slices.Sort(all)
	if len(slices.Compact(slices.Clone(all))) != len(all) {
		return Link{}, fmt.Errorf("every group address can be used only once per device")
	}
	return l, nil
}

// conflict looks for an address that other devices use in a way that does not
// fit. Several devices can follow the same command. But a status needs its own
// address: if it were a command as well, one device would switch the others,
// or two devices would switch each other forever.
func (ls Links) conflict(id string, link Link) (address, other string) {
	for otherID, l := range ls {
		if otherID == id {
			continue
		}
		for _, address := range link.status() {
			if slices.Contains(l.all(), address) {
				return address, otherID
			}
		}
		for _, address := range link.commands() {
			if slices.Contains(l.status(), address) {
				return address, otherID
			}
		}
	}
	return "", ""
}
