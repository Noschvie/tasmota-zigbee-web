// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package commands

import (
	"errors"
	"slices"
	"testing"

	"github.com/noschvie/tasmota-zigbee-web/internal/simbridge"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

func (f fixture) readMap(t *testing.T) state.NetworkMap {
	t.Helper()
	if err := f.ReadMap(); err != nil {
		t.Fatal(err)
	}
	f.eventually(t, "map", func() bool { return f.store.NetworkMap().Command.Phase != state.Running })
	return f.store.NetworkMap()
}

func TestReadMap(t *testing.T) {
	f := startGroups(t, func(b *simbridge.Bridge, _ *Timeouts) {
		b.SetNeighbors("0x0000", // more than one part
			simbridge.Neighbor{Short: "0xE1A7", Type: "Router", Relation: "Child", Quality: 120},
			simbridge.Neighbor{Short: "0x0002", Type: "Device", Relation: "Child", Quality: 60},
			simbridge.Neighbor{Short: "0x0007", Type: "Router", Relation: "None", Quality: 5},
			simbridge.Neighbor{Short: "0x9999", Type: "Router", Relation: "None", Quality: 7})
		b.SetNeighbors("0xE1A7", simbridge.Neighbor{Short: "0x0005", Type: "Router", Relation: "Sibling", Quality: 90})
		b.SetNeighbors("0x0005")
		b.SetNeighbors("0x0006", simbridge.Neighbor{Short: "0x0005", Type: "Router", Relation: "Sibling", Quality: 40}) // in no other table
	})
	network := f.readMap(t)
	if network.Command.Error != "" || network.ReadAt.IsZero() {
		t.Fatalf("map = %+v", network)
	}
	var ids []string
	for _, table := range network.Tables {
		ids = append(ids, table.ID)
	}
	if want := []string{tasmota.Coordinator, lamp, alone, shelf, plug}; !slices.Equal(ids, want) {
		t.Errorf("asked %v, want %v", ids, want)
	}
	if got := network.Tables[0].Neighbors; len(got) != 4 || got[0].ID != lamp || got[3].ID != "0x9999" {
		t.Errorf("neighbors of the bridge = %+v", got)
	}
	if got := network.Tables[2].Problem; got != "No answer from the device." {
		t.Errorf("silent router: %q", got)
	}
	if f.sent("ZbMap 0x0002") != 0 || f.sent("ZbMap 0x9999") != 0 {
		t.Errorf("asked an end device or an unknown one: %v", f.bridge.Commands())
	}
}

func TestReadMapFails(t *testing.T) {
	f := start(t)
	before := f.readMap(t)
	f.bridge.SetMute(true)
	after := f.readMap(t)
	if after.Command.Error != "No answer from the bridge." || !after.ReadAt.Equal(before.ReadAt) || len(after.Tables) != len(before.Tables) {
		t.Errorf("map = %+v", after)
	}
	f.bridge.SetOnline(false)
	f.eventually(t, "offline", func() bool { return !f.store.Bridge().Controllable() })
	if err := f.ReadMap(); !errors.Is(err, ErrUnavailable) {
		t.Errorf("offline: %v", err)
	}
}
