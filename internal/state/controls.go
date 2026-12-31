// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package state

import (
	"slices"
	"strings"

	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// Clusters of the values that can be controlled.
const (
	ClusterOnOff = "0x0006"
	ClusterLevel = "0x0008"
	ClusterColor = "0x0300"
	// ClusterBattery (Power Configuration) has the state of the battery.
	ClusterBattery = "0x0001"
	// Groups and scenes are kept by the device itself.
	ClusterGroups = "0x0004"
	ClusterScenes = "0x0005"
)

// Light types of Tasmota (ZbLight).
const (
	LightOnOff    = 0
	LightDimmable = 1
	LightCT       = 2
	LightRGBCW    = 5
)

// dimmableModels are lamps that are recognized by their model ID, for bridges
// that have not stored a light type for them.
var dimmableModels = []string{
	"Zigbee 3.0 DALI CONV LI", // Osram Sylvania
}

// HasInput reports whether an endpoint is known to have the input cluster.
func (d Device) HasInput(cluster string) bool {
	return slices.ContainsFunc(d.Endpoints, func(e Endpoint) bool {
		return e.Clusters != nil && slices.Contains(e.Clusters.Input, cluster)
	})
}

// LightType is the light type from the bridge or else from the model, -1 if
// the device is not known to be a light.
func (d Device) LightType() int {
	switch {
	case d.Light != nil:
		return *d.Light
	case slices.Contains(dimmableModels, d.Model):
		return LightDimmable
	}
	return -1
}

// IsLight reports whether a device is, as far as known, a light.
func (d Device) IsLight() bool {
	return d.LightType() >= LightOnOff || d.Dimmable() || d.HasColorTemperature()
}

// Switchable reports whether a device gets a power switch.
func (d Device) Switchable() bool {
	return d.Power != nil || d.controllable(ClusterOnOff, !d.HasBattery())
}

// Dimmable reports whether a device gets a control for the brightness.
func (d Device) Dimmable() bool {
	byType := d.LightType() >= LightDimmable
	return !d.excluded(byType) && (d.Dimmer != nil || d.controllable(ClusterLevel, byType))
}

// HasColorTemperature reports whether a device gets a control for it.
func (d Device) HasColorTemperature() bool {
	light := d.LightType()
	byType := light == LightCT || light == LightRGBCW
	return !d.excluded(byType) && (d.CT != nil || d.controllable(ClusterColor, byType))
}

// HasBattery reports whether a device has reported the state of its battery.
// Such devices are sensors and remote controls, hardly ever switches.
func (d Device) HasBattery() bool {
	return slices.ContainsFunc(d.Values, func(v Value) bool { return strings.HasPrefix(v.Name, "Battery") })
}

// Sleeps reports whether a device probably runs on a battery and only answers
// while it is awake. Some lamps and switches have the cluster without a battery.
func (d Device) Sleeps() bool {
	return d.HasBattery() || d.HasInput(ClusterBattery) && !d.HasInput(ClusterOnOff) && !d.IsLight()
}

// excluded reports whether the light type stored in the bridge rules out a
// control, also against clusters and reported values: a DALI converter offers
// color temperature even if the connected lamp has none. The model alone never
// rules anything out.
func (d Device) excluded(byType bool) bool { return d.Light != nil && !byType }

// controllable combines what the clusters and the type of a device say.
func (d Device) controllable(cluster string, byType bool) bool {
	return d.HasInput(cluster) || !d.ClustersKnown() && byType
}

// ClustersKnown reports whether all endpoints have been described. Green
// Power does not count: it has no functions, and not every device describes it.
func (d Device) ClustersKnown() bool {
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

// CanJoinGroups reports whether a device can be added to a group: a device
// that can be controlled and has, as far as known, the cluster for groups.
func (d Device) CanJoinGroups() bool {
	return d.Complete() && (d.Switchable() || d.Dimmable()) && d.controllable(ClusterGroups, true)
}

// CanStoreScenes reports the same for scenes.
func (d Device) CanStoreScenes() bool { return d.controllable(ClusterScenes, true) }

// GroupEndpoint is the endpoint that is added to groups: the first one with
// the cluster for groups, or else the first one, which gets all commands. It
// is 0 if no endpoint is known; the bridge chooses one then.
func (d Device) GroupEndpoint() int {
	first := 0
	for _, endpoint := range d.Endpoints {
		if endpoint.ID == tasmota.EndpointGreenPower {
			continue
		}
		if endpoint.Clusters != nil && slices.Contains(endpoint.Clusters.Input, ClusterGroups) {
			return endpoint.ID
		}
		if first == 0 {
			first = endpoint.ID
		}
	}
	return first
}
