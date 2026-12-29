// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"slices"

	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// Clusters that decide which controls a device gets.
const (
	clusterOnOff = "0x0006"
	clusterLevel = "0x0008"
	clusterColor = "0x0300"
)

// clusterNames are names from the Zigbee Cluster Library.
var clusterNames = map[string]string{
	"0x0000":     "Basic",
	"0x0001":     "Power Configuration",
	"0x0002":     "Device Temperature",
	"0x0003":     "Identify",
	"0x0004":     "Groups",
	"0x0005":     "Scenes",
	clusterOnOff: "On/Off",
	"0x0007":     "On/Off Switch Configuration",
	clusterLevel: "Level Control",
	"0x000A":     "Time",
	"0x0019":     "OTA Upgrade",
	"0x0020":     "Poll Control",
	"0x0021":     "Green Power",
	"0x0101":     "Door Lock",
	"0x0102":     "Window Covering",
	"0x0201":     "Thermostat",
	"0x0202":     "Fan Control",
	"0x0204":     "Thermostat User Interface",
	clusterColor: "Color Control",
	"0x0301":     "Ballast Configuration",
	"0x0400":     "Illuminance Measurement",
	"0x0402":     "Temperature Measurement",
	"0x0403":     "Pressure Measurement",
	"0x0405":     "Humidity Measurement",
	"0x0406":     "Occupancy Sensing",
	"0x0500":     "IAS Zone",
	"0x0501":     "IAS ACE",
	"0x0502":     "IAS Warning Device",
	"0x0702":     "Metering",
	"0x0B04":     "Electrical Measurement",
	"0x1000":     "Touchlink Commissioning",
}

func clusterViews(ids []string) []ClusterView {
	var views []ClusterView
	for _, id := range ids {
		views = append(views, ClusterView{ID: id, Name: clusterNames[id]})
	}
	return views
}

type support int

const (
	supportUnknown support = iota // not all clusters are known
	supported
	unsupported
)

// clusterSupport says whether a device can be controlled with a cluster.
func clusterSupport(d state.Device, cluster string) support {
	for _, endpoint := range d.Endpoints {
		if endpoint.Clusters != nil && slices.Contains(endpoint.Clusters.Input, cluster) {
			return supported
		}
	}
	if clustersKnown(d) {
		return unsupported
	}
	return supportUnknown
}

// Light types of Tasmota (ZbLight).
const (
	lightDimmable = 1
	lightCT       = 2
	lightRGBCW    = 5
)

// dimmableModels are lamps that are recognized by their model ID, for bridges
// that have not stored a light type for them.
var dimmableModels = []string{
	"Zigbee 3.0 DALI CONV LI", // Osram Sylvania
}

// lightSupport says which controls a device gets because of its type. It only
// counts as long as the clusters are unknown.
func lightSupport(d state.Device) (level, colorTemp bool) {
	if d.Light != nil {
		return *d.Light >= lightDimmable, *d.Light == lightCT || *d.Light == lightRGBCW
	}
	return slices.Contains(dimmableModels, d.Model), false
}

// controllable combines what the clusters and the type of a device say.
func controllable(d state.Device, cluster string, byType bool) bool {
	s := clusterSupport(d, cluster)
	return s == supported || s == supportUnknown && byType
}

// clustersKnown reports whether all endpoints have been described. Green
// Power does not count: it has no functions, and not every device describes it.
func clustersKnown(d state.Device) bool {
	described := 0
	for _, endpoint := range d.Endpoints {
		switch {
		case endpoint.Clusters != nil:
			described++
		case endpoint.ID != tasmota.EndpointGreenPower:
			return false
		}
	}
	return described > 0
}
