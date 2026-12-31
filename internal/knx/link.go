// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package knx connects Zigbee devices with KNX group addresses through the
// Semantic KNX Gateway (github.com/Noschvie/semantic-knx-gateway): telegrams
// switch and dim the devices, and their reported state goes to the bus.
package knx

import (
	"cmp"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Ref refers to a datapoint of the gateway. The group address is an attribute
// of the datapoint: it can change in ETS, while the datapoint stays the same.
// The names in the file are those of the API of the gateway.
type Ref struct {
	// ID is the ID in the gateway, the one that counts. It is "" until the
	// gateway was asked for the address.
	ID string `json:"id,omitempty"`
	// DatapointID is the ID in the ETS export ("GA-417"). It is only there for
	// people who read the file.
	DatapointID string `json:"datapointId,omitempty"`
	// Address is the last known group address ("1/2/3"); "" is no reference.
	Address string `json:"ga"`
}

// At refers to the datapoint that has a group address.
func At(address string) Ref { return Ref{Address: address} }

// UnmarshalJSON also reads the files of older versions, which only have the
// group address, or other names. They lack the DatapointID, so they are saved
// with the new names as soon as the gateway has told it.
func (r *Ref) UnmarshalJSON(data []byte) error {
	if json.Unmarshal(data, &r.Address) == nil {
		return nil
	}
	type plain Ref
	file := struct {
		*plain
		OldID      string `json:"datapoint"`
		OldAddress string `json:"address"`
	}{plain: (*plain)(r)}
	if err := json.Unmarshal(data, &file); err != nil {
		return err
	}
	r.ID, r.Address = cmp.Or(r.ID, file.OldID), cmp.Or(r.Address, file.OldAddress)
	return nil
}

// Link holds the datapoints of a device.
type Link struct {
	Switch           Ref `json:"switch,omitzero"`           // DPT 1, from the bus
	SwitchStatus     Ref `json:"switchStatus,omitzero"`     // DPT 1, to the bus
	Brightness       Ref `json:"brightness,omitzero"`       // DPT 5.001, from the bus
	BrightnessStatus Ref `json:"brightnessStatus,omitzero"` // DPT 5.001, to the bus
	Dimming          Ref `json:"dimming,omitzero"`          // DPT 3.007, from the bus
	Contact          Ref `json:"contact,omitzero"`          // DPT 1, to the bus: door or window
	Housing          Ref `json:"housing,omitzero"`          // DPT 1, to the bus: housing of the sensor
	// OnBrightness is the brightness in percent that a telegram to switch on
	// sets; 0 leaves it to the device.
	OnBrightness int `json:"onBrightness,omitempty"`
}

// Links are the links of the devices of one bridge by IEEE address.
type Links map[string]Link

// device is a device of one of the bridges. The IEEE address alone is not
// enough: a device that has moved to another bridge can still be known to the
// old one.
type device struct{ bridge, id string }

func (d device) compare(other device) int {
	return cmp.Or(strings.Compare(d.bridge, other.bridge), strings.Compare(d.id, other.id))
}

// links are the links of all bridges.
type links map[device]Link

// of returns the links of one bridge.
func (ls links) of(bridge string) Links {
	found := Links{}
	for d, link := range ls {
		if d.bridge == bridge {
			found[d.id] = link
		}
	}
	return found
}

// refs are the used references of a link; they can be changed.
func (l *Link) refs() []*Ref {
	return slices.DeleteFunc([]*Ref{&l.Switch, &l.Brightness, &l.Dimming, &l.SwitchStatus, &l.BrightnessStatus, &l.Contact, &l.Housing},
		func(r *Ref) bool { return r.Address == "" })
}

// The group addresses of a link.
func (l Link) commands() []string { return used(l.Switch, l.Brightness, l.Dimming) }
func (l Link) status() []string {
	return used(l.SwitchStatus, l.BrightnessStatus, l.Contact, l.Housing)
}
func (l Link) all() []string { return slices.Concat(l.commands(), l.status()) }

func used(refs ...Ref) []string {
	var addresses []string
	for _, ref := range refs {
		if ref.Address != "" {
			addresses = append(addresses, ref.Address)
		}
	}
	return addresses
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
	for _, ref := range l.refs() {
		var err error
		if ref.Address, err = parseAddress(ref.Address); err != nil {
			return Link{}, err
		}
	}
	if l.OnBrightness < 0 || l.OnBrightness > 100 {
		return Link{}, fmt.Errorf("the brightness when switched on must be between 1 and 100 percent")
	}
	if l.OnBrightness > 0 && l.Switch.Address == "" {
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
func (ls links) conflict(id device, link Link) (address string, other device) {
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
	return "", device{}
}
