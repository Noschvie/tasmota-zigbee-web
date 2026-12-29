// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package commands

import (
	"context"
	"fmt"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// Dim moves the brightness of a device until DimStop, at most by some percent
// of the whole range. The device does that by itself: if the stop gets lost,
// it ends at the limit.
//
// Unlike the other actions, Dim and DimStop do not wait in the queue. A stop
// that waits for the answer of another device would come seconds too late, and
// a start that waits could overtake its stop. The new brightness is read when
// the movement has ended.
func (s *Service) Dim(id string, up bool, percent int) error {
	if percent < 1 || percent > 100 {
		return fmt.Errorf("%w: the brightness can be moved by 1 to 100 percent", ErrInvalid)
	}
	return s.dim(id, func(to tasmota.Receiver) (tasmota.Command, time.Duration) { return to.Dim(up, percent) })
}

// DimStop ends the movement that Dim has started.
func (s *Service) DimStop(id string) error {
	return s.dim(id, func(to tasmota.Receiver) (tasmota.Command, time.Duration) { return to.DimStop(), 0 })
}

// dim sends a command at once; duration is how long it takes the device.
func (s *Service) dim(id string, build func(tasmota.Receiver) (command tasmota.Command, duration time.Duration)) error {
	device, bridge, ok := s.store.Device(id)
	switch {
	case !ok:
		return ErrUnknownDevice
	case !device.Complete():
		return ErrIncomplete
	case !bridge.Controllable():
		return ErrUnavailable
	}
	command, duration := build(tasmota.ToDevice(device.ShortAddress, 0))
	if err := s.queue.send(context.Background(), command); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if timer := s.dimmed[id]; timer != nil {
		timer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(duration+s.timeouts.Readback, func() {
		s.mu.Lock()
		latest := s.dimmed[id] == timer
		if latest {
			delete(s.dimmed, id)
		}
		s.mu.Unlock()
		if latest {
			s.readLevel(id)
		}
	})
	s.dimmed[id] = timer
	return nil
}

// readLevel asks a device for its brightness and whether it is on. Without an
// answer the known values stay.
func (s *Service) readLevel(id string) {
	for _, v := range values {
		if d, bridge, ok := s.store.Device(id); ok && bridge.Controllable() &&
			(v.attribute == "Dimmer" || v.attribute == "Power" && d.Switchable()) {
			_ = s.readValue(context.Background(), id, v, false)
		}
	}
}
