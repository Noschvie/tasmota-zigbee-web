// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import "github.com/noschvie/tasmota-zigbee-web/internal/state"

const (
	clusterOnOff = state.ClusterOnOff
	clusterLevel = state.ClusterLevel
	clusterColor = state.ClusterColor
)

// clusterNames are names from the Zigbee Cluster Library.
var clusterNames = map[string]string{
	"0x0000":            "Basic",
	"0x0001":            "Power Configuration",
	"0x0002":            "Device Temperature",
	"0x0003":            "Identify",
	state.ClusterGroups: "Groups",
	state.ClusterScenes: "Scenes",
	clusterOnOff:        "On/Off",
	"0x0007":            "On/Off Switch Configuration",
	clusterLevel:        "Level Control",
	"0x000A":            "Time",
	"0x0019":            "OTA Upgrade",
	"0x0020":            "Poll Control",
	"0x0021":            "Green Power",
	"0x0101":            "Door Lock",
	"0x0102":            "Window Covering",
	"0x0201":            "Thermostat",
	"0x0202":            "Fan Control",
	"0x0204":            "Thermostat User Interface",
	clusterColor:        "Color Control",
	"0x0301":            "Ballast Configuration",
	"0x0400":            "Illuminance Measurement",
	"0x0402":            "Temperature Measurement",
	"0x0403":            "Pressure Measurement",
	"0x0405":            "Humidity Measurement",
	"0x0406":            "Occupancy Sensing",
	"0x0500":            "IAS Zone",
	"0x0501":            "IAS ACE",
	"0x0502":            "IAS Warning Device",
	"0x0702":            "Metering",
	"0x0B04":            "Electrical Measurement",
	"0x1000":            "Touchlink Commissioning",
}

func clusterViews(ids []string) []ClusterView {
	var views []ClusterView
	for _, id := range ids {
		views = append(views, ClusterView{ID: id, Name: clusterNames[id]})
	}
	return views
}
