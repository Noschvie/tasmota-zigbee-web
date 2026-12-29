// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// Clusters that decide which controls a device gets.
const (
	clusterOnOff = state.ClusterOnOff
	clusterLevel = state.ClusterLevel
	clusterColor = state.ClusterColor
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
	if d.HasInput(cluster) {
		return supported
	}
	if clustersKnown(d) {
		return unsupported
	}
	return supportUnknown
}

// lightSupport says which controls a device gets because of its type while its
// clusters are unknown.
func lightSupport(d state.Device) (level, colorTemp bool) {
	light := d.LightType()
	return light >= state.LightDimmable, light == state.LightCT || light == state.LightRGBCW
}

// excluded reports whether the light type stored in the bridge rules out a
// control, also against clusters and reported values: a DALI converter offers
// color temperature even if the connected lamp has none. The model alone never
// rules anything out.
func excluded(d state.Device, byType bool) bool { return d.Light != nil && !byType }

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
