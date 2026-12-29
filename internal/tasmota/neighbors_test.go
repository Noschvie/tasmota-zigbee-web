// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package tasmota

import (
	"slices"
	"testing"
)

// The format is from the source of Tasmota 16.1.0 (Z_Mgmt_Lqi_Bind_Rsp).
func TestNeighbors(t *testing.T) {
	topics, err := NewTopics("bridge", DefaultFullTopic, DefaultPrefixes)
	if err != nil {
		t.Fatal(err)
	}
	parse := func(payload string) *NeighborPart {
		t.Helper()
		message, err := topics.Parse("tele/bridge/RESULT", []byte(payload))
		if err != nil {
			t.Fatal(err)
		}
		return message.Neighbors
	}
	part := parse(`{"ZbMap":{"Device":"0x0000","Status":0,"StatusMessage":"SUCCESS","Total":4,"Start":1,"Map":[
		{"Device":"0xe1a7","Name":"Lamp","DeviceType":"Router","RxOnWhenIdle":true,"Relationship":"Child","PermitJoin":null,"Depth":1,"LinkQuality":255},
		{"Device":"0xFFFE","DeviceType":"Device","RxOnWhenIdle":false,"Relationship":"None","PermitJoin":false,"Depth":255,"LinkQuality":0},
		{"Device":"0x2916","DeviceType":"Device","RxOnWhenIdle":false,"Relationship":"Child","PermitJoin":false,"Depth":1,"LinkQuality":0}]}}`)
	want := []Neighbor{{"0xE1A7", TypeRouter, RelationChild, 255}, {"0x2916", TypeEndDevice, RelationChild, 0}}
	if part == nil || part.ShortAddress != Coordinator || part.Last || !slices.Equal(part.Neighbors, want) {
		t.Fatalf("part = %+v", part)
	}
	if part = parse(`{"ZbMap":{"Device":"0x0000","Status":0,"Total":4,"Start":4,"Map":[{"Device":"0x0001"}]}}`); part == nil || !part.Last {
		t.Errorf("last part = %+v", part)
	}
	// Tasmota does not go on after an empty part.
	if part = parse(`{"ZbMap":{"Device":"0xE1A7","Status":0,"Total":4,"Start":2,"Map":[]}}`); part == nil || !part.Last {
		t.Errorf("empty part = %+v", part)
	}
	if part = parse(`{"ZbMap":{"Device":"0xE1A7","Status":132,"StatusMessage":"NOT_SUPPORTED","Total":0,"Start":1,"Map":[]}}`); part == nil || part.Status != 132 {
		t.Errorf("refusal = %+v", part)
	}
	if part = parse(`{"ZbMap":"Done"}`); part != nil {
		t.Errorf("confirmation = %+v", part)
	}
}
