// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package commands

import (
	"context"
	"errors"

	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// value is an attribute that can be read from a device.
type value struct {
	attribute string
	offered   func(state.Device) bool // whether the device should have it
	known     func(state.Device) bool
	reported  func(tasmota.DeviceReport) bool
}

// values are in the order in which they are read. Devices that are not known
// to have one are never asked: battery devices sleep and would not answer.
var values = []value{
	{"Power",
		func(d state.Device) bool { return d.HasInput(state.ClusterOnOff) || d.LightType() >= state.LightOnOff },
		func(d state.Device) bool { return d.Power != nil },
		func(r tasmota.DeviceReport) bool { return r.Power != nil }},
	{"Dimmer",
		func(d state.Device) bool {
			return d.HasInput(state.ClusterLevel) || d.LightType() >= state.LightDimmable
		},
		func(d state.Device) bool { return d.Dimmer != nil },
		func(r tasmota.DeviceReport) bool { return r.Dimmer != nil }},
	{"CT",
		func(d state.Device) bool {
			if d.Light != nil { // color lamps have the cluster too, but not all have CT
				return *d.Light == state.LightCT || *d.Light == state.LightRGBCW
			}
			return d.HasInput(state.ClusterColor)
		},
		func(d state.Device) bool { return d.CT != nil },
		func(r tasmota.DeviceReport) bool { return r.CT != nil }},
}

// readMissing asks devices for values that the bridge does not know.
func (s *Service) readMissing(ctx context.Context, asked map[string]bool) {
	for _, d := range s.store.Snapshot().Devices {
		if asked[d.ShortAddress] && d.Complete() && (d.Reachable == nil || *d.Reachable) {
			_ = s.readLight(ctx, d.ID, true)
			_ = s.readValues(ctx, d.ID, true) // the page says "Not reported yet"
		}
	}
}

// readLight asks the bridge for the light type of a lamp. ZbInfo has it too, but
// only in a field that is documented as internal.
func (s *Service) readLight(ctx context.Context, id string, background bool) error {
	if d, _, ok := s.store.Device(id); !ok || !d.IsLight() {
		return nil
	}
	result, err := s.queue.add(&job{timeout: s.timeouts.Query, background: background, prepare: func() (request, error) {
		d, _, ok := s.store.Device(id)
		if !ok {
			return request{}, ErrUnknownDevice
		}
		short := d.ShortAddress
		return request{command: tasmota.Light(short), match: func(m tasmota.Message) (bool, error) {
			for _, report := range m.Lights {
				if report.ShortAddress == short {
					return true, nil // stored by HandleMessage
				}
			}
			return false, rejected(m, "ZbLight")
		}}, nil
	}})
	if err != nil {
		return err
	}
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// readValues asks a device for its values, in the background only for the
// missing ones. It fails if the first one is not answered; a device that has
// answered may lack one of the others.
func (s *Service) readValues(ctx context.Context, id string, background bool) error {
	answered := false
	for _, v := range values {
		d, _, ok := s.store.Device(id)
		if !ok {
			return ErrUnknownDevice
		}
		if !v.offered(d) || background && v.known(d) {
			continue
		}
		err := s.readValue(ctx, id, v, background)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil && !(answered && errors.Is(err, ErrTimeout)) {
			return err
		}
		answered = true
	}
	return nil
}

// readValue asks a device for one value and waits for the answer.
func (s *Service) readValue(ctx context.Context, id string, v value, background bool) error {
	result, err := s.queue.add(&job{timeout: s.timeouts.Send, background: background, prepare: func() (request, error) {
		d, _, ok := s.store.Device(id)
		if !ok {
			return request{}, ErrUnknownDevice
		}
		short := d.ShortAddress
		return request{command: tasmota.ToDevice(short, 0).Read(v.attribute), match: func(m tasmota.Message) (bool, error) {
			for _, report := range m.Received {
				if report.ShortAddress == short && v.reported(report) {
					return true, nil
				}
			}
			return false, rejected(m, "ZbSend")
		}}, nil
	}})
	if err != nil {
		return err
	}
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
