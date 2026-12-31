// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package commands

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// The actions return once the command is queued; the state of the device (or
// of pairing) shows the progress and the result.

// Devices can round a value or limit it to what they support. A report counts
// as the requested value within these distances.
const (
	dimmerTolerance = 3 // of 254
	ctTolerance     = 5 // mired
)

// Clusters of the values that are set.
const (
	clusterOnOff = 0x0006
	clusterLevel = 0x0008
	clusterColor = 0x0300
)

// change is a new value for a device or a group.
type change struct {
	kind      state.CommandKind
	attribute string // as Tasmota names it
	cluster   int
	command   func(tasmota.Receiver) tasmota.Command
	// check says whether a report has the value, whether it is the requested
	// one, and what to tell if it stays different.
	check func(tasmota.DeviceReport) (reported, ok bool, problem string)
}

func powerChange(power tasmota.Power) change {
	return change{state.Power, "Power", clusterOnOff,
		func(r tasmota.Receiver) tasmota.Command { return r.Power(power) },
		func(report tasmota.DeviceReport) (reported, ok bool, problem string) {
			if report.Power == nil {
				return false, false, ""
			}
			// The result of toggle is not known in advance: any value counts.
			on := *report.Power
			return true, power == tasmota.PowerToggle || on == (power == tasmota.PowerOn),
				map[bool]string{true: "The device reports that it is still on.", false: "The device reports that it is still off."}[on]
		}}
}

func dimmerChange(percent int) (change, error) {
	if percent < 0 || percent > 100 {
		return change{}, fmt.Errorf("%w: the brightness must be between 0 and 100 percent", ErrInvalid)
	}
	return change{state.Dimmer, "Dimmer", clusterLevel,
		func(r tasmota.Receiver) tasmota.Command { return r.Dimmer(percent) },
		func(report tasmota.DeviceReport) (reported, ok bool, problem string) {
			if report.Dimmer == nil {
				return false, false, ""
			}
			return true, near(*report.Dimmer, tasmota.DimmerRaw(percent), dimmerTolerance),
				fmt.Sprintf("The device reports %d %% instead of %d %%.", tasmota.DimmerPercent(*report.Dimmer), percent)
		}}, nil
}

func ctChange(mired int) (change, error) {
	if mired < tasmota.MinCT || mired > tasmota.MaxCT {
		return change{}, fmt.Errorf("%w: the color temperature must be between %d and %d mired", ErrInvalid, tasmota.MinCT, tasmota.MaxCT)
	}
	return change{state.CT, "CT", clusterColor,
		func(r tasmota.Receiver) tasmota.Command { return r.CT(mired) },
		func(report tasmota.DeviceReport) (reported, ok bool, problem string) {
			if report.CT == nil {
				return false, false, ""
			}
			return true, near(*report.CT, mired, ctTolerance),
				fmt.Sprintf("The device reports %d mired instead of %d.", *report.CT, mired)
		}}, nil
}

func near(a, b, tolerance int) bool { return max(a-b, b-a) <= tolerance }

// Power switches a device.
func (s *Service) Power(id string, power tasmota.Power) error {
	return s.setValue(id, powerChange(power))
}

// Dimmer sets the brightness in percent.
func (s *Service) Dimmer(id string, percent int) error {
	c, err := dimmerChange(percent)
	if err != nil {
		return err
	}
	return s.setValueThen(id, c, func() error { s.readPower(id, percent > 0); return nil })
}

// readPower asks a device whether it is on, unless it is known to be as
// expected. The brightness also switches a lamp, but not every lamp reports
// that by itself. Without an answer the known value stays: the brightness is
// confirmed already.
func (s *Service) readPower(id string, expected bool) {
	device, _, ok := s.store.Device(id)
	if !ok || !device.Switchable() || device.Power != nil && *device.Power == expected {
		return
	}
	_ = s.wait(&job{timeout: s.timeouts.Send, prepare: func() (request, error) {
		device, _, ok := s.store.Device(id)
		if !ok {
			return request{}, ErrUnknownDevice
		}
		short := device.ShortAddress
		return request{command: tasmota.ToDevice(short, 0).Read("Power"), match: func(m tasmota.Message) (bool, error) {
			for _, report := range m.Received {
				if report.ShortAddress == short && report.Power != nil {
					return true, nil
				}
			}
			return false, rejected(m, "ZbSend")
		}}, nil
	}})
}

// ColorTemperature sets the color temperature in mired.
func (s *Service) ColorTemperature(id string, mired int) error {
	c, err := ctChange(mired)
	if err != nil {
		return err
	}
	return s.setValue(id, c)
}

// setValue changes a value of a device. "Done" only means that the bridge has
// accepted the command; the value reported by the device decides.
func (s *Service) setValue(id string, c change) error {
	return s.setValueThen(id, c, func() error { return nil })
}

// setValueThen does the same and runs then after a success.
func (s *Service) setValueThen(id string, c change, then func() error) error {
	different := "" // written by match, read after the job has ended
	return s.actionThen(id, c.kind, s.timeouts.Send, func(short string) request {
		to := tasmota.ToDevice(short, 0)
		return request{command: c.command(to), readback: s.readback(to, c.attribute), match: func(m tasmota.Message) (bool, error) {
			for _, report := range m.Received {
				if report.ShortAddress != short {
					continue
				}
				if reported, ok, problem := c.check(report); ok {
					return true, nil
				} else if reported {
					different = problem
				}
			}
			return false, cmp.Or(rejected(m, "ZbSend"), refused(m, short, c.cluster))
		}}
	}, func() string { return different }, then)
}

// readback is the command that reads a new value, if the bridge does not do
// that by itself.
func (s *Service) readback(to tasmota.Receiver, attribute string) *tasmota.Command {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.noReadback {
		return nil
	}
	read := to.Read(attribute)
	return &read
}

// ReadAttribute asks a device for the value of an attribute.
func (s *Service) ReadAttribute(id string, target tasmota.Target) error {
	if err := target.Check(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return s.action(id, state.ReadAttribute, s.timeouts.Send, func(short string) request {
		return request{command: tasmota.ReadAttribute(short, target), match: matchRead(short, target)}
	}, func() string {
		return "The device did not report " + target.Label() + ". It may not have this attribute, or it is asleep."
	})
}

func matchRead(short string, target tasmota.Target) matcher {
	return func(m tasmota.Message) (bool, error) {
		for _, report := range m.Received {
			if report.ShortAddress != short {
				continue
			}
			if _, ok := target.Find(report); ok {
				return true, nil
			}
		}
		return false, cmp.Or(rejected(m, "ZbSend"), refused(m, short, target.Cluster))
	}
}

// WriteAttribute changes an attribute and reads it again: it succeeds when the
// device reports the new value.
func (s *Service) WriteAttribute(id string, write tasmota.Write) error {
	confirmed, different := false, false // written by match, read after the job has ended
	return s.action(id, state.WriteAttribute, s.timeouts.Send, func(short string) request {
		read := tasmota.ReadAttribute(short, write.Target)
		return request{command: write.Command(short), readback: &read, match: func(m tasmota.Message) (bool, error) {
			if m.Response != nil && m.Response.ShortAddress == short && m.Response.Written(write.Cluster) {
				confirmed = true
			}
			for _, report := range m.Received {
				if report.ShortAddress != short {
					continue
				}
				if value, ok := write.Find(report); ok && write.Matches(value) {
					// The new value of an unknown attribute cannot be compared.
					if confirmed || write.Comparable() {
						return true, nil
					}
				} else if ok {
					different = true
				}
			}
			return false, cmp.Or(rejected(m, "ZbSend"), refused(m, short, write.Cluster))
		}}
	}, func() string {
		switch {
		case different:
			return "The device still reports another value for " + write.Label() + "."
		case confirmed:
			return "The device accepted the value, but did not report it afterwards."
		}
		return "The device did not confirm the new value of " + write.Label() + "."
	})
}

// Remove asks a device to leave the network and removes it from the list of the
// bridge. Nobody reports whether the device has left; if it was asleep, it
// comes back with its next message.
func (s *Service) Remove(id string) error {
	device, bridge, ok := s.store.Device(id)
	switch {
	case !ok:
		return ErrUnknownDevice
	case !device.Complete():
		return ErrIncomplete
	case !bridge.Controllable():
		return ErrUnavailable
	case !s.store.BeginCommand(id, state.Remove):
		return ErrBusy
	}
	step := func(name string, command func(short string) tasmota.Command) (<-chan error, error) {
		return s.queue.add(&job{timeout: s.timeouts.Query, prepare: func() (request, error) {
			device, _, ok := s.store.Device(id)
			if !ok {
				return request{}, ErrUnknownDevice
			}
			return request{command: command(device.ShortAddress), match: func(m tasmota.Message) (bool, error) {
				return m.Results[name] == "Done", rejected(m, name)
			}}, nil
		}})
	}
	left, err := step("ZbLeave", tasmota.Leave)
	if err != nil {
		s.store.EndCommand(id, sentence(err))
		return err
	}
	go func() {
		err := <-left
		if err == nil {
			time.Sleep(s.timeouts.Leave)
			var forgotten <-chan error
			if forgotten, err = step("ZbForget", tasmota.Forget); err == nil {
				err = <-forgotten
			}
		}
		if err != nil {
			problem := deviceProblem(err)
			if errors.Is(err, ErrTimeout) {
				problem = bridgeSilent()
			}
			s.store.EndCommand(id, problem)
			return
		}
		s.store.Remove(id)
		signal(s.unsavedClusters)
		signal(s.unsavedGroups)
	}()
	return nil
}

// Rename stores a name for the device in the bridge.
func (s *Service) Rename(id, name string) error {
	if err := tasmota.CheckName(name); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return s.action(id, state.Name, s.timeouts.Query, func(short string) request {
		return request{command: tasmota.SetName(short, name), match: func(m tasmota.Message) (bool, error) {
			if m.Renamed != nil && m.Renamed.ShortAddress == short {
				if m.Renamed.Name != name {
					return false, fmt.Errorf("the bridge stored the name %q instead", m.Renamed.Name)
				}
				return true, nil
			}
			return false, rejected(m, "ZbName")
		}}
	}, bridgeSilent)
}

// RefreshDevice reads what the bridge knows about a device, then the current
// values from the device itself.
func (s *Service) RefreshDevice(id string) error {
	return s.actionThen(id, state.Refresh, s.timeouts.Query, func(short string) request {
		return request{command: tasmota.DeviceInfo(short), match: matchInfo(short)}
	}, bridgeSilent, func() error {
		_ = s.readLight(context.Background(), id, false) // the type known so far stays
		return s.readValues(context.Background(), id, false)
	})
}

// SetLight stores in the bridge what kind of lamp a device is. It decides which
// controls the device gets.
func (s *Service) SetLight(id string, light int) error {
	if light < 0 || light > tasmota.MaxLight {
		return fmt.Errorf("%w: unknown lamp type", ErrInvalid)
	}
	return s.actionThen(id, state.Light, s.timeouts.Query, func(short string) request {
		return request{command: tasmota.SetLight(short, light), match: func(m tasmota.Message) (bool, error) {
			for _, report := range m.Lights {
				if report.ShortAddress == short {
					return true, nil
				}
			}
			return m.Results["ZbLight"] == "Done", rejected(m, "ZbLight")
		}}
	}, bridgeSilent, func() error {
		if err := s.readLight(context.Background(), id, false); err != nil && !errors.Is(err, ErrTimeout) {
			return err
		}
		if d, _, ok := s.store.Device(id); !ok || d.Light == nil || *d.Light != light {
			return errors.New("the bridge did not confirm the new lamp type")
		}
		return nil
	})
}

// Probe asks a device for its endpoints and clusters. It succeeds when every
// endpoint has answered; what was reported until then is kept in any case.
func (s *Service) Probe(id string) error {
	var missing map[int]bool // endpoints without an answer; nil before the list
	return s.action(id, state.Probe, s.timeouts.Probe, func(short string) request {
		answered := map[int]bool{}
		return request{command: tasmota.Probe(short), match: func(m tasmota.Message) (bool, error) {
			if m.ActiveEndpoints != nil && missing == nil {
				missing = map[int]bool{}
				for _, endpoint := range m.ActiveEndpoints {
					// Green Power has no functions, and not every device or
					// firmware describes it.
					if endpoint != tasmota.EndpointGreenPower && !answered[endpoint] {
						missing[endpoint] = true
					}
				}
			}
			if m.Clusters != nil && m.Clusters.ShortAddress == short {
				answered[m.Clusters.Endpoint] = true
				delete(missing, m.Clusters.Endpoint)
			}
			if missing != nil && len(missing) == 0 {
				s.want(short, true) // the bridge may know more now, e.g. the model
				return true, nil
			}
			return false, rejected(m, "ZbProbe")
		}}
	}, func() string {
		if missing != nil {
			return "The device did not describe all of its endpoints."
		}
		return ""
	})
}

func bridgeSilent() string { return "No answer from the bridge." }

// action queues a command for a device. onTimeout explains a missing answer;
// "" means that the device did not answer at all.
func (s *Service) action(id string, kind state.CommandKind, timeout time.Duration, build func(short string) request, onTimeout func() string) error {
	return s.actionThen(id, kind, timeout, build, onTimeout, func() error { return nil })
}

// actionThen is an action with more work after the command has succeeded.
func (s *Service) actionThen(id string, kind state.CommandKind, timeout time.Duration, build func(short string) request, onTimeout func() string, then func() error) error {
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

	result, err := s.queue.add(&job{timeout: timeout, prepare: func() (request, error) {
		device, _, ok := s.store.Device(id)
		if !ok {
			return request{}, ErrUnknownDevice
		}
		return build(device.ShortAddress), nil
	}})
	if err != nil {
		s.store.EndCommand(id, sentence(err))
		return err
	}
	go func() {
		err := <-result
		problem := s.problemOf(id, err)
		if errors.Is(err, ErrTimeout) {
			if text := onTimeout(); text != "" {
				problem = text
			}
		}
		if err == nil {
			problem = s.problemOf(id, then())
		}
		s.store.EndCommand(id, problem)
	}()
	return nil
}

// PermitJoin opens the network for new devices for one minute, or closes it.
func (s *Service) PermitJoin(open bool) error {
	if !s.store.Bridge().Controllable() {
		return ErrUnavailable
	}
	if !s.store.BeginPairingCommand() {
		return ErrBusy
	}
	result, err := s.queue.add(&job{timeout: s.timeouts.Join, prepare: func() (request, error) {
		return request{command: tasmota.PermitJoin(open), match: func(m tasmota.Message) (bool, error) {
			if m.PermitJoin != nil && *m.PermitJoin == open {
				return true, nil
			}
			// A network that is closed already may only be confirmed.
			if !open && m.Results["ZbPermitJoin"] == "Done" && !s.store.Bridge().Pairing.Open {
				return true, nil
			}
			return false, rejected(m, "ZbPermitJoin")
		}}, nil
	}})
	if err != nil {
		s.store.EndPairingCommand(sentence(err))
		return err
	}
	go func() {
		err := <-result
		problem := deviceProblem(err)
		if errors.Is(err, ErrTimeout) {
			problem = bridgeSilent()
		}
		s.store.EndPairingCommand(problem)
	}()
	return nil
}

// Refresh reads the options, the device list and all devices again.
func (s *Service) Refresh() error {
	if bridge := s.store.Bridge(); !bridge.BrokerConnected || bridge.Presence != state.Online {
		return ErrUnavailable
	}
	s.requestReload()
	return nil
}
