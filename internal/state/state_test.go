// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package state

import (
	"fmt"
	"slices"
	"testing"

	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

const ieee = "0x000D6F00AABBCCDD"

func ptr[T any](v T) *T { return &v }

func TestIncompleteDeviceBecomesComplete(t *testing.T) {
	var changes []string
	s := New("bridge", nil, nil, func(c Change) { changes = append(changes, c.Devices...) })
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
	s := New("bridge", nil, nil, func(Change) { changes++ })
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
	s := New("bridge", nil, nil, nil)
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
	s := New("bridge", nil, nil, nil)
	s.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", IEEEAddress: ieee})
	s.SetDeviceList([]tasmota.DeviceRef{})
	if d := s.Snapshot().Devices; len(d) != 0 {
		t.Errorf("devices = %+v", d)
	}
}

func TestCommandStatus(t *testing.T) {
	s := New("bridge", nil, nil, nil)
	s.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", IEEEAddress: ieee})
	if !s.BeginCommand(ieee, Power) || s.BeginCommand(ieee, Power) {
		t.Error("a busy device accepts a second command")
	}
	s.EndCommand(ieee, "no answer")
	if d, _, _ := s.Device(ieee); d.Command.Phase != Failed || d.Command.Error != "no answer" {
		t.Errorf("command = %+v", d.Command)
	}
	if !s.BeginCommand(ieee, Power) {
		t.Error("no new command after a failure")
	}
	if s.BeginCommand("0x0000000000000001", Power) {
		t.Error("command for an unknown device")
	}
}

// Clusters belong to the IEEE address, so they survive a new short address
// and the removal of the device.
func TestClustersFollowTheIEEEAddress(t *testing.T) {
	s := New("bridge", nil, nil, nil)
	report := tasmota.ClusterReport{ShortAddress: "0xE1A7", Endpoint: 15, Input: []string{"0x0006"}}
	if s.SetClusters(report) {
		t.Error("clusters of an unknown device stored")
	}
	s.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", IEEEAddress: ieee, Endpoints: []int{242, 15}})
	before, _, _ := s.Device(ieee)
	if !s.SetClusters(report) {
		t.Fatal("clusters not stored")
	}
	if len(before.Endpoints) != 2 || before.Endpoints[0].ID != 15 || before.Endpoints[0].Clusters != nil {
		t.Errorf("copy changed: %+v", before.Endpoints)
	}
	s.SetDeviceList([]tasmota.DeviceRef{})
	s.Report(tasmota.DeviceReport{ShortAddress: "0x0002", IEEEAddress: ieee})
	if d, _, _ := s.Device(ieee); len(d.Endpoints) != 1 || d.Endpoints[0].Clusters == nil || d.Endpoints[0].Clusters.Input[0] != "0x0006" {
		t.Errorf("endpoints = %+v", d.Endpoints)
	}
	table := s.Clusters()
	delete(table[ieee], 15)
	if len(s.Clusters()[ieee]) != 1 {
		t.Error("Clusters does not return a copy")
	}
}

// Every change grows the revision, so that a browser can tell which of two
// answers is newer, also after a restart.
func TestRevision(t *testing.T) {
	s := New("bridge", nil, nil, nil)
	last := s.Snapshot().Revision
	if last < 1e12 {
		t.Errorf("revision starts at %d", last)
	}
	for name, change := range map[string]func(){
		"bridge":  func() { s.UpdateBridge(func(b *Bridge) { b.Ready = !b.Ready }) },
		"pairing": func() { s.BeginPairingCommand() },
		"removed": func() {
			s.SetDeviceList([]tasmota.DeviceRef{{ShortAddress: "0xE1A7"}})
			last = s.Snapshot().Revision
			s.SetDeviceList(nil)
		},
	} {
		change()
		if now := s.Snapshot().Revision; now <= last {
			t.Errorf("%s: revision %d after %d", name, now, last)
		}
		last = s.Snapshot().Revision
	}
}

func TestValuesAreMerged(t *testing.T) {
	s := New("bridge", nil, nil, nil)
	const id = "0x0000000000000001"
	report := func(live bool, values ...tasmota.Value) {
		s.Report(tasmota.DeviceReport{ShortAddress: "0x0001", IEEEAddress: id, Live: live, Values: values})
	}
	report(false, tasmota.Value{Endpoint: 1, Name: "Temperature", Text: "20"})
	report(true, tasmota.Value{Endpoint: 1, Name: "Humidity", Text: "40"}, tasmota.Value{Endpoint: 1, Name: "Temperature", Text: "21"})
	report(false, tasmota.Value{Endpoint: 1, Name: "Temperature", Text: "21"})
	d, _, _ := s.Device(id)
	if len(d.Values) != 2 || d.Values[0].Name != "Humidity" || d.Values[1].Text != "21" || d.Values[1].At.IsZero() {
		t.Errorf("values = %+v", d.Values)
	}
	for i := range 2 * maxValues {
		report(true, tasmota.Value{Endpoint: 2, Name: fmt.Sprint("A", i), Text: "1"})
	}
	if d, _, _ := s.Device(id); len(d.Values) != maxValues {
		t.Errorf("%d values", len(d.Values))
	}
}

func TestRemove(t *testing.T) {
	const id = "0x0000000000000001"
	s := New("bridge", ClusterTable{id: {1: {Input: []string{"0x0006"}}}}, nil, nil)
	s.Report(tasmota.DeviceReport{ShortAddress: "0x0001", IEEEAddress: id, Endpoints: []int{1}})
	s.Remove(id)
	s.Remove(id) // no longer there
	if _, _, ok := s.Device(id); ok || len(s.Clusters()) != 0 {
		t.Errorf("still known, clusters %v", s.Clusters())
	}
}
