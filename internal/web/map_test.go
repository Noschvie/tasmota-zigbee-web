// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/url"
	"strings"
	"testing"

	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

func meshDevices(ids ...string) []state.Device {
	var devices []state.Device
	for _, id := range ids {
		devices = append(devices, state.Device{ID: id, ShortAddress: id, Name: "Device " + id})
	}
	return devices
}

func grown(tables []state.NeighborTable, ids ...string) map[string]*meshNode {
	nodes := buildMesh(tables, meshDevices(ids...), "Bridge")
	growTree(nodes)
	byID := map[string]*meshNode{}
	for _, n := range nodes {
		byID[n.id] = n
	}
	return byID
}

func parentOf(n *meshNode) string {
	if n.parent == nil {
		return ""
	}
	return n.parent.other(n).id
}

func TestTree(t *testing.T) {
	router, end := tasmota.TypeRouter, tasmota.TypeEndDevice
	nodes := grown([]state.NeighborTable{
		{ID: tasmota.Coordinator, Neighbors: []state.Neighbor{
			{ID: "0x000A", Type: router, Quality: 200}, {ID: "0x000B", Type: router, Quality: 20}, {ID: "0x000C", Type: end, Quality: 200}}},
		{ID: "0x000A", Neighbors: []state.Neighbor{{ID: "0x000B", Type: router, Quality: 150}, {ID: tasmota.Coordinator, Quality: 90}}},
		{ID: "0x000B", Neighbors: []state.Neighbor{{ID: "0x000C", Type: end, Relation: tasmota.RelationChild, Quality: 30}, {ID: "0x000D", Quality: 0}}},
	}, "0x000A", "0x000B", "0x000C", "0x000E")
	for id, want := range map[string]string{
		"0x000A": tasmota.Coordinator,
		"0x000B": "0x000A", // two good connections instead of a weak one
		"0x000C": "0x000B", // the parent, although the bridge hears it better
		"0x000D": "0x000B", // not in the list of the bridge
		"0x000E": "",
	} {
		if got := parentOf(nodes[id]); got != want {
			t.Errorf("parent of %s = %q, want %q", id, got, want)
		}
	}
	if to, from := nodes["0x000A"].parent.heard(nodes["0x000A"]); to != 200 || from != 90 {
		t.Errorf("signal = %d, %d", to, from)
	}
	if got := nodes["0x000A"].parent.quality(); got != 90 {
		t.Errorf("weaker direction = %d", got)
	}
}

// Boxes never cover each other, and everything is inside the drawing.
func TestDrawing(t *testing.T) {
	var tables []state.NeighborTable
	ids := []string{"0x0001", "0x0002", "0x0003", "0x0004", "0x0005", "0x0006"}
	for i, id := range ids[:5] { // a full mesh and one device without a connection
		table := state.NeighborTable{ID: id}
		for j, other := range append([]string{tasmota.Coordinator}, ids[:5]...) {
			if other != id {
				table.Neighbors = append(table.Neighbors, state.Neighbor{ID: other, Type: tasmota.TypeRouter, Quality: 30 + 25*((i+j)%5)})
			}
		}
		tables = append(tables, table)
	}
	nodes := buildMesh(tables, meshDevices(ids...), "Bridge")
	growTree(nodes)
	d := draw(arrange(nodes))
	if len(d.Nodes) != 7 || len(d.Links) != 15 {
		t.Fatalf("%d boxes, %d lines", len(d.Nodes), len(d.Links))
	}
	for i, a := range d.Nodes {
		if a.X < 0 || a.Y < 0 || a.X+nodeWidth > d.Width || a.Y+nodeHeight > d.Height {
			t.Errorf("%s is outside", a.Label)
		}
		for _, b := range d.Nodes[i+1:] {
			if a.X == b.X && max(a.Y-b.Y, b.Y-a.Y) < nodeHeight {
				t.Errorf("%s covers %s", a.Label, b.Label)
			}
		}
	}
}

func TestMapPage(t *testing.T) {
	handler, store, fake, _ := setup(t, "/zigbee")
	body := get(handler, "/zigbee/map").Body.String()
	contains(t, body, "Not read yet", `hx-post="/zigbee/map"`, `aria-current="page">Map`)
	lacks(t, body, "map-scroll")

	store.BeginMap()
	contains(t, get(handler, "/zigbee/map").Body.String(), "Asking device 1 of at least 1…", "disabled")
	store.EndMap([]state.NeighborTable{
		{ID: tasmota.Coordinator, Neighbors: []state.Neighbor{{ID: lamp, Type: tasmota.TypeRouter, Quality: 142}, {ID: "0x77F2", Type: tasmota.TypeEndDevice}}},
		{ID: lamp, Problem: "No answer from the device."}}, "")
	body = get(handler, "/zigbee/map").Body.String()
	contains(t, body, `href="/zigbee`+lampPath+`"`, "&lt;b&gt;Lamp&lt;/b&gt;", "142", "No answer from the device.", "Unknown device")
	lacks(t, body, "<b>Lamp")

	csrf := token(t, body)
	if w := post(handler, "/zigbee/map", url.Values{"csrf_token": {csrf}}); w.Code != 202 || strings.Join(fake.calls, ",") != "read map" {
		t.Errorf("status %d, calls %v", w.Code, fake.calls)
	}
	if w := post(handler, "/zigbee/map", nil); w.Code != 403 || !strings.Contains(w.Body.String(), "out of date") {
		t.Errorf("no token: %d", w.Code)
	}
}

// Reports of values do not send the map again, new names do.
func TestMapChanged(t *testing.T) {
	_, store, _, _ := setup(t, "")
	h := &handler{Dependencies: Dependencies{State: store}}
	store.EndMap([]state.NeighborTable{{ID: tasmota.Coordinator, Neighbors: []state.Neighbor{{ID: lamp, Quality: 100}}}}, "")
	h.Location = store.NetworkMap().ReadAt.Location()
	changed := h.mapChanged()
	store.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Power: ptr(false)})
	if changed() {
		t.Error("changed by a value")
	}
	store.Rename(tasmota.DeviceRef{ShortAddress: "0xE1A7", Name: "Desk"})
	if !changed() {
		t.Error("not changed by a name")
	}
}
