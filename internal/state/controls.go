// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package state

import "slices"

// Clusters of the values that can be controlled.
const (
	ClusterOnOff = "0x0006"
	ClusterLevel = "0x0008"
	ClusterColor = "0x0300"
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
