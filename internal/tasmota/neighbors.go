// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package tasmota

import "encoding/json"

// Coordinator is the short address of the bridge itself.
const Coordinator = "0x0000"

// Neighbors asks the bridge or a router which devices it hears. The bridge
// answers with one or more Message.Neighbors and asks for the next part by itself.
func Neighbors(short string) Command { return Command{Name: "ZbMap", Payload: short} }

// NeighborPart is a part of the neighbor table of a device (ZbMap).
type NeighborPart struct {
	ShortAddress string
	Status       int // 0 is success
	Text         string
	// Last is true if no further part follows.
	Last      bool
	Neighbors []Neighbor
}

// DeviceType is the role of a device in the network.
type DeviceType string

// The types as Tasmota names them. Only the first two forward messages.
const (
	TypeCoordinator DeviceType = "Coordinator"
	TypeRouter      DeviceType = "Router"
	TypeEndDevice   DeviceType = "Device"
)

// Relations of a neighbor to the device that reports it. Others have no
// meaning here.
const (
	RelationParent = "Parent"
	RelationChild  = "Child"
)

// Neighbor is one device in a neighbor table.
type Neighbor struct {
	ShortAddress string
	Type         DeviceType
	Relation     string
	// Quality is how well the reporting device hears the neighbor, 1 to 255;
	// 0 if unknown.
	Quality int
}

// networkAddress is like normalize, but accepts the coordinator.
func networkAddress(address string) string {
	if address = upperHex(address); address == Coordinator {
		return address
	}
	if address = normalize(address, shortAddress); address >= "0xFFF8" {
		return "" // not the address of a device
	}
	return address
}

// parseNeighbors reads {"Device":"0x0000","Status":0,"Total":4,"Start":1,"Map":[…]}.
func parseNeighbors(raw json.RawMessage) *NeighborPart {
	var answer struct {
		Device, StatusMessage string
		Status, Total, Start  int
		Map                   []struct {
			Device, Relationship string
			DeviceType           DeviceType
			LinkQuality          json.RawMessage
		}
	}
	if json.Unmarshal(raw, &answer) != nil {
		return nil
	}
	part := &NeighborPart{ShortAddress: networkAddress(answer.Device), Status: answer.Status, Text: answer.StatusMessage,
		// An empty part ends the table, even if more was announced.
		Last: len(answer.Map) == 0 || answer.Start-1+len(answer.Map) >= answer.Total}
	if part.ShortAddress == "" {
		return nil
	}
	for _, entry := range answer.Map {
		short := networkAddress(entry.Device)
		if short == "" || short == part.ShortAddress {
			continue
		}
		neighbor := Neighbor{ShortAddress: short, Type: entry.DeviceType, Relation: entry.Relationship}
		if quality := parseNumber(entry.LinkQuality, 255); quality != nil {
			neighbor.Quality = *quality
		}
		part.Neighbors = append(part.Neighbors, neighbor)
	}
	return part
}
