// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package state

import (
	"slices"
	"strconv"
)

// housingAttribute is the contact in the housing of the Sonoff models below.
// Tasmota has no name for it. The attribute belongs to the manufacturer: in other
// models the same number means something else, e.g. in the valve TRVZB.
const housingAttribute = "FC11/2000"

var housingModels = []string{"SNZB-04P", "SNZB-04PR2", "SNZT-04P"}

// HousingAttribute returns the name of the attribute with the contact in the
// housing. The housing models do not use the tamper bit of the zone status for
// it, so that bit is left out (as in Zigbee2MQTT); it would always say "closed".
func (d Device) HousingAttribute() string {
	if slices.Contains(housingModels, d.Model) {
		return housingAttribute
	}
	return "Tamper"
}

// ContactOpen tells if the door or window is open, nil if it is not reported.
func (d Device) ContactOpen() *bool { return d.flag("Contact") }

// HousingOpen tells if the housing of the device is open, nil if it is not
// reported.
func (d Device) HousingOpen() *bool { return d.flag(d.HousingAttribute()) }

// HasContact reports whether a device has a contact for a door or window, also
// if it has not reported it since the start.
func (d Device) HasContact() bool {
	return d.ContactOpen() != nil || slices.Contains(housingModels, d.Model)
}

// HasHousing reports the same for the contact in the housing.
func (d Device) HasHousing() bool {
	return d.HousingOpen() != nil || slices.Contains(housingModels, d.Model)
}

// flag returns the first value of an attribute that is 0 or something else.
func (d Device) flag(name string) *bool {
	for _, value := range d.Values {
		if number, err := strconv.ParseFloat(value.Text, 64); value.Name == name && err == nil {
			set := number != 0
			return &set
		}
	}
	return nil
}
