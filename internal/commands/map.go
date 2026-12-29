// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package commands

import (
	"cmp"
	"errors"
	"fmt"

	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// ReadMap asks the bridge and all routers for their neighbors. Between two
// devices, commands of users go first.
func (s *Service) ReadMap() error {
	if !s.store.Bridge().Controllable() {
		return ErrUnavailable
	}
	if !s.store.BeginMap() {
		return ErrBusy
	}
	go func() {
		tables, err := s.readTables()
		problem := ""
		switch {
		case errors.Is(err, ErrTimeout): // only of the bridge itself
			problem = bridgeSilent()
		case err != nil:
			problem = sentence(err)
		}
		s.store.EndMap(tables, problem)
	}()
	return nil
}

// readTables starts with the bridge and follows the routers. Only these have a
// neighbor table; other devices may sleep and are never asked.
func (s *Service) readTables() ([]state.NeighborTable, error) {
	var tables []state.NeighborTable
	pending := []string{tasmota.Coordinator}
	known := map[string]bool{tasmota.Coordinator: true} // pending or done
	seen := map[string]bool{}                           // in any table
	for len(pending) > 0 {
		id := pending[0]
		pending = pending[1:]
		s.store.MapProgress(len(tables), len(known))
		table, err := s.readTable(id)
		if err != nil {
			return nil, err
		}
		tables = append(tables, table)
		for _, neighbor := range table.Neighbors {
			seen[neighbor.ID] = true
			if _, _, listed := s.store.Device(neighbor.ID); listed && neighbor.Type == tasmota.TypeRouter && !known[neighbor.ID] {
				known[neighbor.ID] = true
				pending = append(pending, neighbor.ID)
			}
		}
		if len(pending) > 0 {
			continue
		}
		// Nobody has reported these, but they have power and may be routers.
		for _, d := range s.store.Snapshot().Devices {
			if !known[d.ID] && !seen[d.ID] && d.Switchable() && (d.Reachable == nil || *d.Reachable) {
				known[d.ID] = true
				pending = append(pending, d.ID)
			}
		}
	}
	return tables, nil
}

// readTable asks one device. That a router does not answer is part of the
// result; an error ends the reading.
func (s *Service) readTable(id string) (state.NeighborTable, error) {
	table := state.NeighborTable{ID: id}
	var neighbors []tasmota.Neighbor // written by match, read after the job has ended
	parts := 0
	result, err := s.queue.add(&job{timeout: s.timeouts.Send, background: true, prepare: func() (request, error) {
		short := id
		if id != tasmota.Coordinator {
			device, _, ok := s.store.Device(id)
			if !ok {
				return request{}, ErrUnknownDevice
			}
			short = device.ShortAddress
		}
		return request{command: tasmota.Neighbors(short), match: func(m tasmota.Message) (bool, error) {
			part := m.Neighbors
			if part == nil || part.ShortAddress != short {
				return false, rejected(m, "ZbMap")
			}
			if part.Status != 0 {
				return false, fmt.Errorf("the device refused the command: %s", cmp.Or(part.Text, fmt.Sprintf("status 0x%02X", part.Status)))
			}
			parts++
			neighbors = append(neighbors, part.Neighbors...)
			return part.Last, nil
		}}, nil
	}})
	if err != nil {
		return table, err
	}
	err = <-result
	switch {
	case err == nil:
	case errors.Is(err, ErrInterrupted), id == tasmota.Coordinator && parts == 0:
		return table, err
	case errors.Is(err, ErrTimeout) && parts > 0:
		table.Problem = "Not all neighbors were reported."
	default:
		table.Problem = deviceProblem(err)
	}

	ids := map[string]string{}
	for _, d := range s.store.Snapshot().Devices {
		ids[d.ShortAddress] = d.ID
	}
	added := map[string]bool{}
	for _, n := range neighbors {
		neighbor := state.Neighbor{ID: cmp.Or(ids[n.ShortAddress], n.ShortAddress), Type: n.Type, Relation: n.Relation, Quality: n.Quality}
		if !added[neighbor.ID] { // a table that changes meanwhile can repeat an entry
			added[neighbor.ID] = true
			table.Neighbors = append(table.Neighbors, neighbor)
		}
	}
	return table, nil
}
