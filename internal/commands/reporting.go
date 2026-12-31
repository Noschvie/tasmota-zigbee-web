// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package commands

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// deviceTask runs several commands for a device in the background.
func (s *Service) deviceTask(id string, kind state.CommandKind, run func() error) error {
	device, bridge, ok := s.store.Device(id)
	switch {
	case !ok:
		return ErrUnknownDevice
	case !device.Complete():
		return ErrIncomplete
	case !bridge.Controllable():
		return ErrUnavailable
	case !s.store.BeginCommand(id, kind):
		return ErrBusy
	}
	go func() { s.store.EndCommand(id, s.problemOf(id, run())) }()
	return nil
}

// askOne sends one command to a device and waits for the answer.
func (s *Service) askOne(id string, build func(short string) request) error {
	return s.wait(&job{timeout: s.timeouts.Send, prepare: func() (request, error) {
		device, _, ok := s.store.Device(id)
		if !ok {
			return request{}, ErrUnknownDevice
		}
		return build(device.ShortAddress), nil
	}})
}

// ReadReporting asks a device which attributes it reports by itself, and for
// its bindings, without which it reports nothing.
func (s *Service) ReadReporting(id string) error {
	return s.deviceTask(id, state.ReadReporting, func() error {
		device, _, _ := s.store.Device(id)
		var failed error
		answered := false
		for _, group := range byCluster(device.Reportable()) {
			err := s.readReporting(id, group)
			if errors.Is(err, ErrInterrupted) || errors.Is(err, ErrTimeout) && !answered {
				return err // it sleeps or is gone
			}
			answered = answered || !errors.Is(err, ErrTimeout)
			if err != nil {
				failed = err
			}
		}
		_ = s.readBindings(id) // only adds a hint
		return failed
	})
}

// byCluster splits attributes into parts that fit into one message.
func byCluster(all []tasmota.Reporting) (groups [][]tasmota.Reporting) {
	for _, r := range all {
		if last := len(groups) - 1; last >= 0 && len(groups[last]) < tasmota.MaxReportingRead &&
			groups[last][0].Endpoint == r.Endpoint && groups[last][0].Cluster == r.Cluster {
			groups[last] = append(groups[last], r)
			continue
		}
		groups = append(groups, []tasmota.Reporting{r})
	}
	return groups
}

// readReporting asks for attributes of one cluster of an endpoint; the answer
// is stored by HandleMessage.
func (s *Service) readReporting(id string, wanted []tasmota.Reporting) error {
	first := wanted[0].Target
	var ids []int
	for _, r := range wanted {
		ids = append(ids, r.ID)
	}
	return s.askOne(id, func(short string) request {
		return request{command: tasmota.ReadReporting(short, first.Endpoint, first.Cluster, ids), match: func(m tasmota.Message) (bool, error) {
			for _, answer := range m.Reporting {
				if answer.ShortAddress == short && slices.ContainsFunc(answer.Known, func(r tasmota.Reporting) bool {
					return r.Endpoint == first.Endpoint && r.Cluster == first.Cluster
				}) {
					return true, nil
				}
			}
			return false, cmp.Or(rejected(m, "ZbSend"), refused(m, short, first.Cluster))
		}}
	})
}

// SetReporting changes when a device reports an attribute, then reads it again:
// it succeeds when the device says that it does what was requested.
func (s *Service) SetReporting(id string, r tasmota.Reporting) error {
	return s.deviceTask(id, state.SetReporting, func() error {
		err := s.askOne(id, func(short string) request {
			return request{command: r.Command(short), match: func(m tasmota.Message) (bool, error) {
				for _, answer := range m.Reporting {
					if answer.ShortAddress != short || !answer.Changed {
						continue
					}
					if answer.Status != 0 {
						return false, fmt.Errorf("the device refused the setting: %s", cmp.Or(answer.Text, fmt.Sprintf("status 0x%02X", answer.Status)))
					}
					return true, nil
				}
				return false, cmp.Or(rejected(m, "ZbSend"), refused(m, short, r.Cluster))
			}}
		})
		if err != nil {
			return err
		}
		if err := s.readReporting(id, []tasmota.Reporting{r}); errors.Is(err, ErrTimeout) {
			return errors.New("the device accepted the setting, but did not report it afterwards")
		} else if err != nil {
			return err
		}
		device, _, _ := s.store.Device(id)
		if known, ok := device.FindReporting(r.Target); !ok || !known.Same(r) {
			return errors.New("the device uses other values than requested")
		}
		return nil
	})
}

// ReadBindings asks a device for its binding table.
func (s *Service) ReadBindings(id string) error {
	return s.deviceTask(id, state.ReadBindings, func() error { return s.readBindings(id) })
}

func (s *Service) readBindings(id string) error {
	if s.store.Bridge().IEEEAddress == "" {
		// Bindings name the bridge by its address. Without it they are shown
		// with an unknown target.
		_ = s.wait(&job{timeout: s.timeouts.Query, prepare: func() (request, error) {
			return request{command: tasmota.BridgeAddress(), match: func(m tasmota.Message) (bool, error) {
				return m.Coordinator != "", rejected(m, "ZbStatus0") // stored by HandleMessage
			}}, nil
		}})
	}
	var bindings state.Bindings // written by match, read after the job has ended
	address := ""
	err := s.askOne(id, func(short string) request {
		address = short
		return request{command: tasmota.ListBindings(short), match: func(m tasmota.Message) (bool, error) {
			part := m.Bindings
			if part == nil || part.ShortAddress != short {
				return false, rejected(m, "ZbBindState")
			}
			switch part.Status {
			case 0:
			case tasmota.StatusNotSupported:
				bindings.Unsupported = true
				return true, nil
			default:
				return false, fmt.Errorf("the device refused to list its bindings: status 0x%02X", part.Status)
			}
			if part.Start <= 1 {
				bindings.List = nil
			}
			bindings.List = append(bindings.List, part.Bindings...)
			return part.Last(), nil
		}}
	})
	if err == nil {
		s.store.SetBindings(address, bindings)
	}
	return err
}

// Bind adds a binding to a device: its messages of a cluster also go to the
// target.
func (s *Service) Bind(id string, b tasmota.Binding) error {
	return s.changeBinding(id, state.Bind, b)
}

// Unbind removes a binding.
func (s *Service) Unbind(id string, b tasmota.Binding) error {
	return s.changeBinding(id, state.Unbind, b)
}

func (s *Service) changeBinding(id string, kind state.CommandKind, b tasmota.Binding) error {
	if err := s.checkBinding(id, kind, b); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return s.deviceTask(id, kind, func() error {
		to := ""
		if b.ToDevice != "" {
			target, _, ok := s.store.Device(b.ToDevice)
			if !ok {
				return errNoTarget
			}
			to = target.ShortAddress
		}
		err := s.askOne(id, func(short string) request {
			command := tasmota.Bind(short, b, to)
			if kind == state.Unbind {
				command = tasmota.Unbind(short, b, to)
			}
			return request{command: command, match: func(m tasmota.Message) (bool, error) {
				if a := m.Bound; a != nil && a.ShortAddress == short && a.Removed == (kind == state.Unbind) {
					if problem := a.Problem(); problem != "" {
						return false, errors.New(problem)
					}
					return true, nil
				}
				return false, rejected(m, command.Name)
			}}
		})
		if err != nil {
			return err
		}
		if err := s.readBindings(id); err != nil {
			return errors.New("the device has confirmed the change, but did not list its bindings afterwards")
		}
		return nil
	})
}

var errNoTarget = errors.New("the bridge does not know the target")

func (s *Service) checkBinding(id string, kind state.CommandKind, b tasmota.Binding) error {
	if err := (tasmota.Target{Endpoint: b.Endpoint, Cluster: b.Cluster}).Check(); err != nil {
		return err
	}
	if b.ToGroup != 0 {
		if !tasmota.ValidGroup(b.ToGroup) {
			return errors.New("the group does not exist")
		}
		return nil
	}
	if b.ToEndpoint < 1 || b.ToEndpoint > 240 {
		return errors.New("choose a target")
	}
	if b.ToDevice == "" {
		return nil
	}
	target, _, ok := s.store.Device(b.ToDevice)
	switch {
	case !ok || !target.Complete():
		return errNoTarget
	case kind == state.Unbind: // also what does not make sense can be removed
		return nil
	case b.ToDevice == id:
		return errors.New("a device cannot be bound to itself")
	}
	cluster := fmt.Sprintf("0x%04X", b.Cluster)
	for _, endpoint := range target.Endpoints {
		if endpoint.ID == b.ToEndpoint && endpoint.Clusters != nil &&
			!slices.Contains(endpoint.Clusters.Input, cluster) && !slices.Contains(endpoint.Clusters.Output, cluster) {
			return fmt.Errorf("the target does not have the cluster %s", cluster)
		}
	}
	return nil
}
