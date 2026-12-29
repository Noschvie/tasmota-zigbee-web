// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package state

import (
	"slices"
	"testing"

	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

func TestGroupsFromFile(t *testing.T) {
	s := New("bridge", nil, GroupTable{0: {Name: "invalid"}, 100: {Name: "Room", Members: []string{"b", "a", "a"},
		Scenes: []Scene{{ID: 2}, {ID: 1, Members: []string{"b"}}, {ID: 1}, {ID: 999}}}}, nil)
	groups := s.Snapshot().Groups
	if len(groups) != 1 || !slices.Equal(groups[0].Members, []string{"a", "b"}) || len(groups[0].Scenes) != 2 || groups[0].Scenes[0].ID != 1 {
		t.Errorf("groups = %+v", groups)
	}
	groups[0].Members[0] = "changed"
	if group, _ := s.Group(100); group.Members[0] != "a" {
		t.Error("a snapshot shares its data with the store")
	}
}

// Only the endpoint that is used for groups counts.
func TestGroupAnswersOfEndpoints(t *testing.T) {
	const id = "0x0000000000000001"
	s := New("bridge", nil, nil, nil)
	s.Report(tasmota.DeviceReport{ShortAddress: "0x0001", IEEEAddress: id, Endpoints: []int{1, 2, 242}})
	s.SetClusters(tasmota.ClusterReport{ShortAddress: "0x0001", Endpoint: 1, Input: []string{"0x0000"}})
	s.SetClusters(tasmota.ClusterReport{ShortAddress: "0x0001", Endpoint: 2, Input: []string{"0x0004", "0x0006"}})
	answer := tasmota.GroupAnswer{ShortAddress: "0x0001", Endpoint: 1, Kind: tasmota.GroupAdded, Group: 100}
	if s.ApplyGroupAnswer(answer) {
		t.Error("wrong endpoint accepted")
	}
	if answer.Endpoint = 2; !s.ApplyGroupAnswer(answer) || s.ApplyGroupAnswer(answer) {
		t.Error("the answer must change the state once")
	}
	if answer.Status, answer.Group = 0x89, 101; s.ApplyGroupAnswer(answer) {
		t.Error("a refused command changed the state")
	}
	if group, _ := s.Group(100); !group.Has(id) {
		t.Errorf("group = %+v", group)
	}
}
