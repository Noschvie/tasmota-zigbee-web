// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package tasmota

import (
	"reflect"
	"testing"
)

func TestGroupCommands(t *testing.T) {
	device, group := ToDevice("0xE1A7", 15), ToGroup(300)
	for want, command := range map[string]Command{
		`{"Group":300,"Send":{"Power":"on"}}`:                              group.Power(PowerOn),
		`{"Group":300,"Send":{"Dimmer":127}}`:                              group.Dimmer(50),
		`{"Group":300,"Read":{"Power":true}}`:                              group.Read("Power"),
		`{"Group":300,"Send":{"RecallScene":"300,2"}}`:                     group.RecallScene(300, 2),
		`{"Device":"0xE1A7","Endpoint":15,"Send":{"AddGroup":300}}`:        device.AddGroup(300),
		`{"Device":"0xE1A7","Endpoint":15,"Send":{"RemoveGroup":300}}`:     device.RemoveGroup(300),
		`{"Device":"0xE1A7","Endpoint":15,"Send":{"GetAllGroups":true}}`:   device.GetGroups(),
		`{"Device":"0xE1A7","Endpoint":15,"Send":"0005!04/2C0102"}`:        device.StoreScene(300, 2),
		`{"Device":"0xE1A7","Endpoint":15,"Send":{"RemoveScene":"300,2"}}`: device.RemoveScene(300, 2),
		`{"Device":"0xE1A7","Send":{"GetSceneMembership":300}}`:            ToDevice("0xE1A7", 0).GetScenes(300),
	} {
		if command.Name != "ZbSend" || command.Payload != want {
			t.Errorf("got %s, want %s", command.Payload, want)
		}
	}
}

func TestGroupAnswers(t *testing.T) {
	topics, err := NewTopics("bridge", DefaultFullTopic, DefaultPrefixes)
	if err != nil {
		t.Fatal(err)
	}
	for fields, want := range map[string]GroupAnswer{
		// The documentation has "<", Tasmota 16 sends "?".
		`"0004<00":"006400","AddGroup":100,"AddGroupStatus":0,"AddGroupStatusMsg":"SUCCESS"`:                          {Kind: GroupAdded, Group: 100},
		`"0004?00":"8A2C01","AddGroup":300,"AddGroupStatus":138`:                                                      {Kind: GroupAdded, Status: 0x8A, Group: 300},
		`"0004?02":"FF00","GetGroupCapacity":255,"GetGroupCount":0,"GetGroup":[]`:                                     {Kind: GroupList, Numbers: []int{}},
		`"0004?02":"FF0264002C01","GetGroupCount":2,"GetGroup":[100,300]`:                                             {Kind: GroupList, Numbers: []int{100, 300}},
		`"0004?03":"8B6400","RemoveGroup":100,"RemoveGroupStatus":139`:                                                {Kind: GroupRemoved, Status: 0x8B, Group: 100},
		`"0005?04":"00640001","StoreSceneStatus":0,"GroupId":100,"SceneId":1`:                                         {Kind: SceneStored, Group: 100, Scene: 1},
		`"0005?02":"00640001","RemoveSceneStatus":0,"GroupId":100,"SceneId":1`:                                        {Kind: SceneRemoved, Group: 100, Scene: 1},
		`"0005?06":"00106400020105","GetSceneMembershipStatus":0,"Capacity":16,"GroupId":100,"ScenePayload":"020105"`: {Kind: SceneList, Group: 100, Numbers: []int{1, 5}},
		`"0005?06":"85106400","GetSceneMembershipStatus":133`:                                                         {Kind: SceneList, Status: 0x85, Group: 100, Numbers: []int{}},
	} {
		message, err := topics.Parse("tele/bridge/SENSOR", []byte(`{"ZbReceived":{"0xE1A7":{"Device":"0xE1A7",`+fields+`,"Endpoint":15,"LinkQuality":80}}}`))
		want.ShortAddress, want.Endpoint = "0xE1A7", 15
		if err != nil || len(message.GroupAnswers) != 1 || !reflect.DeepEqual(message.GroupAnswers[0], want) {
			t.Errorf("%s: %+v, %v", fields, message.GroupAnswers, err)
			continue
		}
		if len(message.Received) != 1 || len(message.Received[0].Values) != 0 {
			t.Errorf("%s became values: %+v", fields, message.Received)
		}
	}
	for _, fields := range []string{`"0004?02":"FF0264"`, `"0004?00":"00"`, `"0005?06":"001064000501"`, `"0005?04":"006400"`, `"0004?02":"xyz"`, `"0004?02":1`, `"0004!00":"640000"`} {
		message, err := topics.Parse("tele/bridge/SENSOR", []byte(`{"ZbReceived":{"0xE1A7":{`+fields+`}}}`))
		if err != nil || len(message.GroupAnswers) != 0 {
			t.Errorf("%s: %+v, %v", fields, message.GroupAnswers, err)
		}
	}
}

func TestGroupAnswerResults(t *testing.T) {
	for _, test := range []struct {
		answer  GroupAnswer
		problem string
	}{
		{GroupAnswer{Kind: GroupAdded, Status: 0x8A}, ""},
		{GroupAnswer{Kind: GroupRemoved, Status: 0x8B}, ""},
		{GroupAnswer{Kind: SceneStored, Status: 0x8B}, "the device refused the command: status 0x8B"},
		{GroupAnswer{Kind: GroupAdded, Status: 0x89}, "the device cannot store more groups"},
		{GroupAnswer{Kind: SceneStored, Status: 0x89}, "the device cannot store more scenes"},
		{GroupAnswer{Kind: SceneStored, Status: 0x85}, "the device does not belong to the group"},
	} {
		if test.answer.OK() != (test.problem == "") || !test.answer.OK() && test.answer.Problem() != test.problem {
			t.Errorf("%+v: %v, %s", test.answer, test.answer.OK(), test.answer.Problem())
		}
	}
}
