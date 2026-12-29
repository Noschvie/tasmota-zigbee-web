// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package state

import (
	"slices"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// ReadMap is the command that asks the network who hears whom.
const ReadMap CommandKind = "read-map"

// NetworkMap is what the bridge and the routers said about their neighbors
// when they were asked last. Tables are never changed, they are shared.
type NetworkMap struct {
	// ReadAt is when that was complete; zero if never since the start.
	ReadAt time.Time
	Tables []NeighborTable
	// Command is the reading. The tables of the last one stay until it is done.
	Command CommandStatus
	// Asked and Known count the devices while it runs. Known can still grow.
	Asked, Known int
}

// NeighborTable has the neighbors of one device.
type NeighborTable struct {
	ID        string // of the device, or tasmota.Coordinator
	Neighbors []Neighbor
	// Problem is why the table is missing or not complete.
	Problem string
}

// Neighbor is a device in the table of another one.
type Neighbor struct {
	// ID is the id of the device. It is the short address if the bridge does
	// not know the device.
	ID       string
	Type     tasmota.DeviceType
	Relation string
	Quality  int // how well the owner of the table hears it; 0 if unknown
}

// NetworkMap returns the last map.
func (s *Store) NetworkMap() NetworkMap {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.networkMap
}

// BeginMap marks the map as being read; false if it is already.
func (s *Store) BeginMap() (ok bool) {
	s.updateMap(func(m *NetworkMap) {
		if ok = m.Command.Phase != Running; ok {
			m.Command, m.Asked, m.Known = CommandStatus{Kind: ReadMap, Phase: Running}, 0, 1
		}
	})
	return ok
}

// MapProgress says how many devices have been asked, and how many are known
// that have to be.
func (s *Store) MapProgress(asked, known int) {
	s.updateMap(func(m *NetworkMap) { m.Asked, m.Known = asked, known })
}

// EndMap stores the new tables. With a problem the last ones stay.
func (s *Store) EndMap(tables []NeighborTable, problem string) {
	s.updateMap(func(m *NetworkMap) {
		m.Command = finished(ReadMap, problem)
		if problem == "" {
			m.ReadAt, m.Tables = time.Now(), slices.Clone(tables)
		}
	})
}

func (s *Store) updateMap(change func(*NetworkMap)) {
	s.mu.Lock()
	change(&s.networkMap)
	s.revision++
	s.mu.Unlock()
	s.notify(Change{Map: true})
}
