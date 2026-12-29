// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package state

import (
	"slices"
	"testing"

	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

const ieee = "0x000D6F00AABBCCDD"

func ptr[T any](v T) *T { return &v }

func TestIncompleteDeviceBecomesComplete(t *testing.T) {
	var changes []string
	s := New("bridge", func(c Change) { changes = append(changes, c.Devices...) })
	s.SetDeviceList([]tasmota.DeviceRef{{ShortAddress: "0xE1A7", Name: "Desk"}})
	if d := s.Snapshot().Devices; len(d) != 1 || d[0].Complete() || d[0].ID != "0xE1A7" {
		t.Fatalf("devices = %+v", d)
	}
	if !s.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", IEEEAddress: ieee, Power: ptr(true)}) {
		t.Error("still incomplete")
	}
	d := s.Snapshot().Devices
	if len(d) != 1 || d[0].ID != ieee || d[0].Name != "Desk" || !*d[0].Power {
		t.Errorf("devices = %+v", d)
	}
	if !slices.Equal(changes, []string{"0xE1A7", "0xE1A7", ieee}) {
		t.Errorf("changes = %v", changes)
	}
}

// A partial report keeps the other values, and an equal one is no change.
func TestReportMerges(t *testing.T) {
	changes := 0
	s := New("bridge", func(Change) { changes++ })
	s.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", IEEEAddress: ieee, Model: "DALI", Power: ptr(false), LinkQuality: ptr(80)})
	s.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Power: ptr(true)})
	first, _, _ := s.Device(ieee)
	if first.Model != "DALI" || !*first.Power || *first.LinkQuality != 80 {
		t.Errorf("device = %+v", first)
	}
	s.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Power: ptr(true)})
	second, _, _ := s.Device(ieee)
	if changes != 2 || second.Revision != first.Revision {
		t.Errorf("%d changes, revision %d then %d", changes, first.Revision, second.Revision)
	}
}

func TestShortAddressChanges(t *testing.T) {
	const other = "0x000D6F0000000001"
	s := New("bridge", nil)
	s.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", IEEEAddress: ieee, Name: "Desk"})
	s.Report(tasmota.DeviceReport{ShortAddress: "0x0002", IEEEAddress: ieee})
	if d := s.Snapshot().Devices; len(d) != 1 || d[0].ShortAddress != "0x0002" || d[0].Name != "Desk" {
		t.Fatalf("after re-join: %+v", d)
	}
	// Another device takes over the address of the first one.
	s.Report(tasmota.DeviceReport{ShortAddress: "0x0002", IEEEAddress: other})
	if d := s.Snapshot().Devices; len(d) != 1 || d[0].ID != other || d[0].Name != "" {
		t.Errorf("after takeover: %+v", d)
	}
}

func TestListRemovesDevices(t *testing.T) {
	s := New("bridge", nil)
	s.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", IEEEAddress: ieee})
	s.SetDeviceList([]tasmota.DeviceRef{})
	if d := s.Snapshot().Devices; len(d) != 0 {
		t.Errorf("devices = %+v", d)
	}
}

func TestCommandStatus(t *testing.T) {
	s := New("bridge", nil)
	s.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", IEEEAddress: ieee})
	if !s.BeginCommand(ieee) || s.BeginCommand(ieee) {
		t.Error("a busy device accepts a second command")
	}
	s.EndCommand(ieee, "no answer")
	if d, _, _ := s.Device(ieee); d.Command.Phase != Failed || d.Command.Error != "no answer" {
		t.Errorf("command = %+v", d.Command)
	}
	if !s.BeginCommand(ieee) {
		t.Error("no new command after a failure")
	}
	if s.BeginCommand("0x0000000000000001") {
		t.Error("command for an unknown device")
	}
}
