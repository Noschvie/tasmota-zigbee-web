// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package tasmota

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Groups and scenes are kept by the devices themselves. The bridge does not
// know them, it only passes on commands and answers.

// Clusters of groups and scenes.
const (
	ClusterGroups = 0x0004
	ClusterScenes = 0x0005
)

// Limits of the numbers. Group 0 is reserved and Tasmota does not support it
// everywhere; the numbers from 0xFFF8 are broadcast addresses.
const (
	MinGroup = 1
	MaxGroup = 0xFFF7
	MinScene = 1
	MaxScene = 254
)

// ValidGroup reports whether a number can be used for a group.
func ValidGroup(id int) bool { return id >= MinGroup && id <= MaxGroup }

// ValidScene reports whether a number can be used for a scene.
func ValidScene(id int) bool { return id >= MinScene && id <= MaxScene }

// MaxLabelLength is the length in bytes of the names of groups and scenes.
const MaxLabelLength = 40

// CheckLabel explains why a group or a scene cannot have a name. The bridge
// does not store it, so it may contain a comma.
func CheckLabel(name string) error {
	switch {
	case strings.TrimSpace(name) == "":
		return errors.New("the name must not be empty")
	case len(name) > MaxLabelLength:
		return fmt.Errorf("the name must not be longer than %d characters (umlauts count twice)", MaxLabelLength)
	case !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl):
		return errors.New("the name contains invalid characters")
	}
	return nil
}

// Receiver is who gets a command: a device, or all devices of a group.
type Receiver struct {
	short    string
	endpoint int
	group    int
}

// ToDevice addresses an endpoint of a device; with endpoint 0 the bridge
// chooses the first one.
func ToDevice(short string, endpoint int) Receiver { return Receiver{short: short, endpoint: endpoint} }

// ToGroup addresses all devices of a group with one Zigbee message.
func ToGroup(group int) Receiver { return Receiver{group: group} }

func (r Receiver) command(action string, value any) Command {
	fields := map[string]any{action: value}
	if r.short == "" {
		fields["Group"] = r.group
	} else {
		fields["Device"] = r.short
		if r.endpoint != 0 {
			fields["Endpoint"] = r.endpoint
		}
	}
	return zbSendFields(fields)
}

// Power switches the receiver.
func (r Receiver) Power(power Power) Command {
	return r.command("Send", map[string]any{"Power": power})
}

// Dimmer sets the brightness in percent.
func (r Receiver) Dimmer(percent int) Command {
	return r.command("Send", map[string]any{"Dimmer": DimmerRaw(percent)})
}

// dimRate is how fast the brightness moves, in levels per second: about ten
// seconds from dark to bright, slow enough to stop at the wanted brightness.
const dimRate = 25

// Dim moves the brightness by some percent of the whole range, or with 100 to
// the end of the range. It returns how long that takes at most. Moving up
// switches a lamp on; moving down ends at the lowest level and does not switch
// it off. These are the commands Move and Step of the cluster 0x0008, the ones
// that move up "with on/off".
func (r Receiver) Dim(up bool, percent int) (Command, time.Duration) {
	move, step, mode := 0x01, 0x02, 1
	if up {
		move, step, mode = 0x05, 0x06, 0
	}
	if percent >= 100 {
		return r.command("Send", fmt.Sprintf("0008!%02X/%02X%02X", move, mode, dimRate)), maxDimmer * time.Second / dimRate
	}
	size := max(1, DimmerRaw(percent))
	tenths := max(1, size*10/dimRate) // two bytes, the low one first
	return r.command("Send", fmt.Sprintf("0008!%02X/%02X%02X%02X%02X", step, mode, size, tenths&0xFF, tenths>>8)),
		time.Duration(tenths) * time.Second / 10
}

// DimStop keeps the brightness that a movement has reached.
func (r Receiver) DimStop() Command { return r.command("Send", map[string]any{"DimmerStop": true}) }

// CT sets the color temperature in mired.
func (r Receiver) CT(mired int) Command { return r.command("Send", map[string]any{"CT": mired}) }

// Read asks for the current value of an attribute, e.g. "Power". In a group
// every device answers for itself.
func (r Receiver) Read(attribute string) Command {
	return r.command("Read", map[string]any{attribute: true})
}

// AddGroup adds the device to a group.
func (r Receiver) AddGroup(group int) Command {
	return r.command("Send", map[string]any{"AddGroup": group})
}

// RemoveGroup removes the device from a group, and with it the scenes it has
// stored for the group.
func (r Receiver) RemoveGroup(group int) Command {
	return r.command("Send", map[string]any{"RemoveGroup": group})
}

// GetGroups asks the device for all its groups.
func (r Receiver) GetGroups() Command {
	return r.command("Send", map[string]any{"GetAllGroups": true})
}

// StoreScene makes the device remember its current state as a scene. Tasmota
// has no name for this command, so it is sent as bytes.
func (r Receiver) StoreScene(group, scene int) Command {
	return r.command("Send", fmt.Sprintf("%04X!%02X/%02X%02X%02X", ClusterScenes, storeScene, group&0xFF, group>>8, scene))
}

// RecallScene restores the state that was stored as a scene.
func (r Receiver) RecallScene(group, scene int) Command {
	return r.command("Send", map[string]any{"RecallScene": fmt.Sprintf("%d,%d", group, scene)})
}

// RemoveScene deletes a scene from the device.
func (r Receiver) RemoveScene(group, scene int) Command {
	return r.command("Send", map[string]any{"RemoveScene": fmt.Sprintf("%d,%d", group, scene)})
}

// GetScenes asks the device for its scenes of a group.
func (r Receiver) GetScenes(group int) Command {
	return r.command("Send", map[string]any{"GetSceneMembership": group})
}

// Commands of the clusters.
const (
	addGroup    = 0x00
	getGroups   = 0x02
	removeGroup = 0x03
	removeScene = 0x02
	storeScene  = 0x04
	getScenes   = 0x06
)

// GroupAnswerKind is the command a device has answered.
type GroupAnswerKind int

const (
	GroupAdded GroupAnswerKind = iota + 1
	GroupList
	GroupRemoved
	SceneStored
	SceneRemoved
	SceneList
)

// Status codes of the Zigbee Cluster Library.
const (
	statusSuccess           = 0x00
	statusInvalidField      = 0x85
	statusInsufficientSpace = 0x89
	statusDuplicate         = 0x8A
	statusNotFound          = 0x8B
)

// GroupAnswer is the answer of a device to a command for groups or scenes.
type GroupAnswer struct {
	ShortAddress string
	Endpoint     int // 0 if not reported
	Kind         GroupAnswerKind
	Status       int
	Group        int // not in a GroupList
	Scene        int // of SceneStored and SceneRemoved
	// Numbers are the groups of a GroupList or the scenes of a SceneList.
	Numbers []int
}

// OK reports whether the device is in the state the command asked for. To add
// what is there already, or to remove what is not, is no error.
func (a GroupAnswer) OK() bool {
	switch a.Kind {
	case GroupAdded:
		return a.Status == statusSuccess || a.Status == statusDuplicate
	case GroupRemoved, SceneRemoved:
		return a.Status == statusSuccess || a.Status == statusNotFound
	}
	return a.Status == statusSuccess
}

// Problem is the status of a command that failed in words.
func (a GroupAnswer) Problem() string {
	switch {
	case a.Status == statusInsufficientSpace && a.Kind == GroupAdded:
		return "the device cannot store more groups"
	case a.Status == statusInsufficientSpace:
		return "the device cannot store more scenes"
	case a.Status == statusInvalidField && a.Kind != GroupAdded:
		return "the device does not belong to the group"
	}
	return fmt.Sprintf("the device refused the command: status 0x%02X", a.Status)
}

// answerKey is a command from a device with its payload, e.g. "0004?02", or
// "0004<02" as in the documentation. The names Tasmota adds ("GetGroup") leave
// out the list of scenes, so the bytes are read instead.
var answerKey = regexp.MustCompile(`^(000[45])[?<]([0-9A-F]{2})$`)

// answerNames are the names Tasmota adds to such answers. They are not
// attributes of the device.
var answerNames = regexp.MustCompile(`^(((Add|View|Get|Remove)Group|(Add|View|Store|Remove)Scene|RemoveAllScenes|GetSceneMembership)(Status|StatusMsg|Capacity|Count)?|GroupId|SceneId|ScenePayload|Capacity)$`)

// parseGroupAnswer finds an answer in the fields of a device in ZbReceived.
func parseGroupAnswer(fields map[string]json.RawMessage, short string, endpoint int) *GroupAnswer {
	for key, raw := range fields {
		match := answerKey.FindStringSubmatch(key)
		if match == nil {
			continue
		}
		var text string
		if json.Unmarshal(raw, &text) != nil {
			continue
		}
		payload, err := hex.DecodeString(text)
		if err != nil {
			continue
		}
		cluster, _ := strconv.ParseUint(match[1], 16, 16) // the expression only allows valid numbers
		command, _ := strconv.ParseUint(match[2], 16, 8)
		if answer, ok := decodeGroupAnswer(int(cluster), int(command), payload); ok {
			answer.ShortAddress, answer.Endpoint = short, endpoint
			return &answer
		}
	}
	return nil
}

func decodeGroupAnswer(cluster, command int, p []byte) (a GroupAnswer, ok bool) {
	number := func(i int) int { return int(p[i]) | int(p[i+1])<<8 } // little endian
	if cluster == ClusterGroups && command == getGroups {           // capacity, count, groups
		if len(p) < 2 || len(p) < 2+2*int(p[1]) {
			return a, false
		}
		a.Kind, a.Numbers = GroupList, []int{}
		for i := range int(p[1]) {
			a.Numbers = append(a.Numbers, number(2+2*i))
		}
		return a, true
	}
	if cluster == ClusterScenes && command == getScenes { // status, capacity, group, count, scenes
		if len(p) < 4 {
			return a, false
		}
		a.Kind, a.Status, a.Group, a.Numbers = SceneList, int(p[0]), number(2), []int{}
		if a.Status == statusSuccess {
			if len(p) < 5 || len(p) < 5+int(p[4]) {
				return a, false
			}
			for _, scene := range p[5 : 5+int(p[4])] {
				a.Numbers = append(a.Numbers, int(scene))
			}
		}
		return a, true
	}
	if len(p) < 3 { // status, group
		return a, false
	}
	a.Status, a.Group = int(p[0]), number(1)
	switch {
	case cluster == ClusterGroups && command == addGroup:
		a.Kind = GroupAdded
	case cluster == ClusterGroups && command == removeGroup:
		a.Kind = GroupRemoved
	case cluster == ClusterScenes && len(p) >= 4 && command == storeScene:
		a.Kind, a.Scene = SceneStored, int(p[3])
	case cluster == ClusterScenes && len(p) >= 4 && command == removeScene:
		a.Kind, a.Scene = SceneRemoved, int(p[3])
	default:
		return a, false
	}
	return a, true
}
