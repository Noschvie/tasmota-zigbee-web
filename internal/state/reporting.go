// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package state

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// Reporting is when a device reports an attribute by itself.
type Reporting struct {
	tasmota.Reporting
	At time.Time // when the device said so
}

// Bindings are the entries of the binding table of a device.
type Bindings struct {
	// Unsupported devices do not tell their bindings.
	Unsupported bool
	List        []tasmota.Binding
	At          time.Time // when the device said so
}

// Reportable returns the attributes the device can report, as far as known,
// with a usual configuration. Without known clusters the reported values count.
func (d Device) Reportable() []tasmota.Reporting {
	var found []tasmota.Reporting
	for _, endpoint := range d.Endpoints {
		if endpoint.ID == tasmota.EndpointGreenPower {
			continue
		}
		for _, r := range tasmota.SuggestedReporting() {
			r.Endpoint = endpoint.ID
			attribute, _ := r.Attribute()
			has := false
			if endpoint.Clusters != nil {
				has = slices.Contains(endpoint.Clusters.Input, fmt.Sprintf("0x%04X", r.Cluster))
			} else {
				has = slices.ContainsFunc(d.Values, func(v Value) bool { return v.Endpoint == endpoint.ID && v.Name == attribute.Name })
			}
			if has && !d.lacks(attribute) {
				found = append(found, r)
			}
		}
	}
	return found
}

// lacks reports whether the lamp type stored in the bridge rules out an
// attribute of the cluster for color.
func (d Device) lacks(a tasmota.Attribute) bool {
	switch {
	case d.Light == nil || fmt.Sprintf("0x%04X", a.Cluster) != ClusterColor:
		return false
	case a.Name == "CT":
		return !d.HasColorTemperature()
	}
	return *d.Light <= LightCT
}

// FindReporting returns what the device said about an attribute.
func (d Device) FindReporting(t tasmota.Target) (Reporting, bool) {
	i := slices.IndexFunc(d.Reporting, func(r Reporting) bool { return r.Target == t })
	if i < 0 {
		return Reporting{}, false
	}
	return d.Reporting[i], true
}

// SetReporting stores what a device said about its reports.
func (s *Store) SetReporting(short string, known []tasmota.Reporting) {
	s.changeDevice(short, func(d *Device) {
		reporting := slices.Clone(d.Reporting)
		for _, r := range known {
			reporting = slices.DeleteFunc(reporting, func(old Reporting) bool { return old.Target == r.Target })
			if len(reporting) < maxValues {
				reporting = append(reporting, Reporting{r, time.Now()})
			}
		}
		slices.SortFunc(reporting, func(a, b Reporting) int {
			return cmp.Or(cmp.Compare(a.Endpoint, b.Endpoint), cmp.Compare(a.Cluster, b.Cluster), cmp.Compare(a.ID, b.ID))
		})
		d.Reporting = reporting
	})
}

// SetBindings stores the binding table of a device.
func (s *Store) SetBindings(short string, bindings Bindings) {
	bindings.At = time.Now()
	s.changeDevice(short, func(d *Device) { d.Bindings = &bindings })
}

// changeDevice changes a device, if it is known.
func (s *Store) changeDevice(short string, change func(*Device)) {
	s.mu.Lock()
	var changed []string
	if device := s.byShort(short); device != nil {
		change(device)
		s.touch(device)
		changed = append(changed, device.ID)
	}
	s.mu.Unlock()
	s.changed(changed)
}
