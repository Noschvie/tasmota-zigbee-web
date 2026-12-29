// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package simbridge

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// Status codes of the Zigbee Cluster Library.
const (
	success           = 0x00
	invalidField      = 0x85
	insufficientSpace = 0x89
	duplicate         = 0x8A
	notFound          = 0x8B
)

// groupCommand handles the commands for groups and scenes; false if the
// message is another one.
func (b *Bridge) groupCommand(device *Device, request sendRequest) bool {
	name, numbers := "", []int(nil)
	switch send := request.Send.(type) {
	case string: // "0005!04/640001"
		payload, err := hex.DecodeString(strings.TrimPrefix(send, "0005!04/"))
		if err != nil || len(payload) != 3 {
			return false
		}
		name, numbers = "StoreScene", []int{int(payload[0]) | int(payload[1])<<8, int(payload[2])}
	case map[string]any:
		for key, value := range send {
			name = key
			for part := range strings.SplitSeq(fmt.Sprint(value), ",") {
				number, _ := strconv.Atoi(part)
				numbers = append(numbers, number)
			}
		}
	default:
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if device.Groups == nil {
		device.Groups = map[int]map[int]Scene{}
	}
	numbers = append(numbers, 0)
	group, scene := numbers[0], numbers[1]
	low, high := byte(group), byte(group>>8)
	scenes, member := device.Groups[group]
	var status byte = success
	switch name {
	case "AddGroup":
		switch {
		case member:
			status = duplicate
		case device.MaxGroups > 0 && len(device.Groups) >= device.MaxGroups:
			status = insufficientSpace
		default:
			device.Groups[group] = map[int]Scene{}
		}
		b.answer(device, request, "0004?00", []byte{status, low, high}, map[string]any{name: group, name + "Status": status, name + "StatusMsg": "?"})
	case "RemoveGroup":
		if !member {
			status = notFound
		}
		delete(device.Groups, group)
		b.answer(device, request, "0004?03", []byte{status, low, high}, map[string]any{name: group, name + "Status": status, name + "StatusMsg": "?"})
	case "GetAllGroups":
		groups := slices.Sorted(maps.Keys(device.Groups))
		payload := []byte{0xFF, byte(len(groups))}
		for _, group := range groups {
			payload = append(payload, byte(group), byte(group>>8))
		}
		b.answer(device, request, "0004?02", payload, map[string]any{"GetGroupCapacity": 255, "GetGroupCount": len(groups), "GetGroup": groups})
	case "StoreScene":
		if !member {
			status = invalidField
		} else {
			scenes[scene] = Scene{device.Power, device.Dimmer, device.CT}
		}
		b.answer(device, request, "0005?04", []byte{status, low, high, byte(scene)}, map[string]any{name + "Status": status, "GroupId": group, "SceneId": scene})
	case "RemoveScene":
		if _, stored := scenes[scene]; !stored {
			status = notFound
		}
		delete(scenes, scene)
		b.answer(device, request, "0005?02", []byte{status, low, high, byte(scene)}, map[string]any{name + "Status": status, "GroupId": group, "SceneId": scene})
	case "GetSceneMembership":
		payload := []byte{success, 16, low, high, byte(len(scenes))}
		if !member {
			payload = []byte{invalidField, 16, low, high}
		}
		for _, id := range slices.Sorted(maps.Keys(scenes)) {
			payload = append(payload, byte(id))
		}
		b.answer(device, request, "0005?06", payload, map[string]any{name + "Status": payload[0], "Capacity": 16, "GroupId": group})
	case "RecallScene": // nobody is told about the new values
		if stored, ok := scenes[scene]; ok {
			device.Power, device.Dimmer, device.CT = stored.Power, stored.Dimmer, stored.CT
		}
	default:
		return false
	}
	return true
}

// answer sends the answer of a device in bytes and in words; devices do not
// answer to a message for a group. mu is held.
func (b *Bridge) answer(device *Device, request sendRequest, key string, payload []byte, words map[string]any) {
	if request.Device == "" {
		return
	}
	words["Device"], words["Endpoint"], words["LinkQuality"] = device.Short, device.endpoint(), device.LinkQuality
	words[key] = strings.ToUpper(hex.EncodeToString(payload))
	message, _ := json.Marshal(map[string]any{"ZbReceived": map[string]any{device.Short: words}})
	b.Publish("tele", "SENSOR", string(message), false)
}
