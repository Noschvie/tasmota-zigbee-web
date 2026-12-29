// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package simbridge

import (
	"encoding/json"
	"slices"
	"time"
)

// Neighbor is an entry of a neighbor table, with the names of Tasmota: Type is
// "Coordinator", "Router" or "Device", Relation is "Parent", "Child", "Sibling"
// or "None".
type Neighbor struct {
	Short, Type, Relation string
	Quality               int
}

// neighborsPerPart is how many entries fit into one Zigbee message.
const neighborsPerPart = 3

// SetNeighbors sets the neighbor table of a device; "0x0000" is the bridge.
// Devices without a table do not answer.
func (b *Bridge) SetNeighbors(short string, neighbors ...Neighbor) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.neighbors == nil {
		b.neighbors = map[string][]Neighbor{}
	}
	b.neighbors[short] = neighbors
}

// sendNeighbors answers ZbMap, also for a device that is not in the list.
func (b *Bridge) sendNeighbors(short string) {
	b.mu.Lock()
	table, answers := b.neighbors[short]
	if device := b.find(short); device != nil && device.Silent {
		answers = false
	}
	name := func(short string) string {
		if device := b.find(short); device != nil {
			return device.Name
		}
		return ""
	}
	var parts []map[string]any
	start := 1
	for part := range slices.Chunk(table, neighborsPerPart) {
		entries := []map[string]any{}
		for _, n := range part {
			entry := map[string]any{"Device": n.Short, "DeviceType": n.Type, "RxOnWhenIdle": n.Type != "Device", "Relationship": n.Relation,
				"PermitJoin": nil, "Depth": 1, "LinkQuality": n.Quality}
			if name := name(n.Short); name != "" {
				entry["Name"] = name
			}
			entries = append(entries, entry)
		}
		parts = append(parts, map[string]any{"Start": start, "Map": entries})
		start += len(part)
	}
	b.mu.Unlock()
	if !answers && short != "0x0000" {
		return
	}
	if len(parts) == 0 {
		parts = []map[string]any{{"Start": 1, "Map": []any{}}}
	}
	for _, part := range parts {
		time.Sleep(b.Delay)
		part["Device"], part["Status"], part["StatusMessage"], part["Total"] = short, 0, "SUCCESS", len(table)
		payload, _ := json.Marshal(map[string]any{"ZbMap": part})
		b.Publish("tele", "RESULT", string(payload), false)
	}
}
