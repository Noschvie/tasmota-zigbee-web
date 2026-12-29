// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package commands

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// Values are sent to a group in one Zigbee message, so its devices follow at
// the same time. They do not confirm such a message; the values they report
// afterwards decide. Groups and scenes are set up device by device, because
// only then each of them answers.

// CreateGroup adds an empty group. No device needs to know about it yet.
func (s *Service) CreateGroup(id int, name string) error {
	if !tasmota.ValidGroup(id) {
		return fmt.Errorf("%w: the number must be between %d and %d", ErrInvalid, tasmota.MinGroup, tasmota.MaxGroup)
	}
	if err := tasmota.CheckLabel(name); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if _, exists := s.store.Group(id); exists {
		return fmt.Errorf("%w: there is already a group with the number %d", ErrInvalid, id)
	}
	if !s.store.CreateGroup(id, name) {
		return fmt.Errorf("%w: there are too many groups", ErrInvalid)
	}
	signal(s.unsavedGroups)
	return nil
}

// RenameGroup changes the name, which only this application knows.
func (s *Service) RenameGroup(id int, name string) error {
	if err := tasmota.CheckLabel(name); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if !s.store.RenameGroup(id, name) {
		return ErrUnknownGroup
	}
	signal(s.unsavedGroups)
	return nil
}

// RenameScene changes the name of a scene, which only this application knows.
func (s *Service) RenameScene(id, scene int, name string) error {
	if err := tasmota.CheckLabel(name); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	group, ok := s.store.Group(id)
	if !ok {
		return ErrUnknownGroup
	}
	if _, ok := findScene(group, scene); !ok {
		return errNoScene
	}
	s.store.NameScene(id, scene, name)
	signal(s.unsavedGroups)
	return nil
}

var errNoScene = fmt.Errorf("%w: the scene does not exist any more", ErrInvalid)

// groupAction runs commands for a group in the background. run returns what
// went wrong, or "".
func (s *Service) groupAction(id int, kind state.CommandKind, run func(state.Group) string) error {
	if _, ok := s.store.Group(id); !ok {
		return ErrUnknownGroup
	}
	if !s.store.Bridge().Controllable() {
		return ErrUnavailable
	}
	if !s.store.BeginGroupCommand(id, kind) {
		return ErrBusy
	}
	go func() {
		problem := ""
		if group, ok := s.store.Group(id); ok { // as it is now that nobody else changes it
			problem = run(group)
		}
		s.store.EndGroupCommand(id, problem)
		signal(s.unsavedGroups)
	}()
	return nil
}

// GroupPower switches all devices of a group.
func (s *Service) GroupPower(id int, power tasmota.Power) error {
	if power == tasmota.PowerToggle {
		return fmt.Errorf("%w: a group can only be switched on or off", ErrInvalid)
	}
	return s.setGroup(id, powerChange(power), state.Device.Switchable)
}

// GroupDimmer sets the brightness of all devices that have one.
func (s *Service) GroupDimmer(id, percent int) error {
	c, err := dimmerChange(percent)
	if err != nil {
		return err
	}
	return s.setGroupThen(id, c, state.Device.Dimmable, func(group state.Group) {
		for _, member := range group.Members {
			if d, _, ok := s.store.Device(member); ok && d.Dimmable() && (d.Reachable == nil || *d.Reachable) {
				s.readPower(member, percent > 0)
			}
		}
	})
}

// GroupColorTemperature sets the color temperature of all devices that have one.
func (s *Service) GroupColorTemperature(id, mired int) error {
	c, err := ctChange(mired)
	if err != nil {
		return err
	}
	return s.setGroup(id, c, state.Device.HasColorTemperature)
}

func (s *Service) setGroup(id int, c change, concerned func(state.Device) bool) error {
	return s.setGroupThen(id, c, concerned, func(state.Group) {})
}

// setGroupThen does the same and runs then after a success.
func (s *Service) setGroupThen(id int, c change, concerned func(state.Device) bool, then func(state.Group)) error {
	return s.groupAction(id, c.kind, func(group state.Group) string {
		to := tasmota.ToGroup(id)
		problem := s.askGroup(group.Members, concerned, c.command(to), s.readback(to, c.attribute),
			func(report tasmota.DeviceReport) (reported, ok bool) {
				reported, ok, _ = c.check(report)
				return reported, ok
			})
		if problem == "" {
			then(group)
		}
		return problem
	})
}

// askGroup sends one command to a group and waits until every concerned
// device has reported what check wants. Devices that the bridge calls not
// reachable are not waited for, unless there is no other.
func (s *Service) askGroup(members []string, concerned func(state.Device) bool, command tasmota.Command, readback *tasmota.Command,
	check func(tasmota.DeviceReport) (reported, ok bool)) string {
	var all, reachable []state.Device
	for _, id := range members {
		if device, _, ok := s.store.Device(id); ok && device.Complete() && concerned(device) {
			all = append(all, device)
			if device.Reachable == nil || *device.Reachable {
				reachable = append(reachable, device)
			}
		}
	}
	if len(all) == 0 {
		return "The group has no device for this command."
	}
	if len(reachable) == 0 {
		reachable = all
	}
	waiting, different := map[string]bool{}, map[string]bool{} // by short address
	for _, device := range reachable {
		waiting[device.ShortAddress] = true
	}
	err := s.wait(&job{timeout: s.timeouts.Send, prepare: func() (request, error) {
		return request{command: command, readback: readback, match: func(m tasmota.Message) (bool, error) {
			for _, report := range m.Received {
				if reported, ok := check(report); ok {
					delete(waiting, report.ShortAddress)
				} else if reported {
					different[report.ShortAddress] = true
				}
			}
			return len(waiting) == 0, rejected(m, "ZbSend")
		}}, nil
	}})
	if !errors.Is(err, ErrTimeout) {
		return deviceProblem(err)
	}
	var silent, others []string
	for _, device := range reachable {
		switch {
		case !waiting[device.ShortAddress]:
		case different[device.ShortAddress]:
			others = append(others, label(device))
		default:
			silent = append(silent, label(device))
		}
	}
	var problems []string
	if len(silent) > 0 {
		problems = append(problems, "No answer from "+strings.Join(silent, ", ")+".")
	}
	if len(others) > 0 {
		problems = append(problems, "Still another value reported by "+strings.Join(others, ", ")+".")
	}
	return strings.Join(problems, " ")
}

func label(d state.Device) string { return cmp.Or(d.Name, d.ShortAddress) }

// wait queues a job and returns its result.
func (s *Service) wait(j *job) error {
	result, err := s.queue.add(j)
	if err != nil {
		return err
	}
	return <-result
}

// askDevice sends a command for groups or scenes to one device and waits for
// its answer.
func (s *Service) askDevice(id string, command func(tasmota.Receiver) tasmota.Command, expected tasmota.GroupAnswer) (answer tasmota.GroupAnswer, err error) {
	err = s.wait(&job{timeout: s.timeouts.Send, prepare: func() (request, error) {
		device, _, ok := s.store.Device(id)
		if !ok {
			return request{}, ErrUnknownDevice
		}
		short := device.ShortAddress
		return request{command: command(tasmota.ToDevice(short, device.GroupEndpoint())), match: func(m tasmota.Message) (bool, error) {
			for _, a := range m.GroupAnswers {
				if a.ShortAddress != short || a.Kind != expected.Kind || a.Group != expected.Group || a.Scene != expected.Scene {
					continue
				}
				if !a.OK() {
					return false, errors.New(a.Problem())
				}
				answer = a
				return true, nil
			}
			return false, cmp.Or(rejected(m, "ZbSend"), refused(m, short, tasmota.ClusterGroups), refused(m, short, tasmota.ClusterScenes))
		}}, nil
	}})
	return answer, err
}

// eachDevice asks several devices one after the other and describes for which
// ones it failed. It stops when the bridge goes away.
func (s *Service) eachDevice(ids []string, ask func(id string) error) string {
	var silent, problems []string
	for _, id := range ids {
		if !s.store.Bridge().Controllable() {
			problems = append(problems, sentence(ErrInterrupted))
			break
		}
		err := ask(id)
		if err == nil {
			continue
		}
		name := id
		if device, _, ok := s.store.Device(id); ok {
			name = label(device)
		}
		if errors.Is(err, ErrInterrupted) || errors.Is(err, ErrQueueFull) {
			problems = append(problems, sentence(err))
			break
		}
		if errors.Is(err, ErrTimeout) {
			silent = append(silent, name)
		} else {
			problems = append(problems, name+": "+err.Error()+".")
		}
	}
	if len(silent) > 0 {
		problems = slices.Insert(problems, 0, "No answer from "+strings.Join(silent, ", ")+".")
	}
	return strings.Join(problems, " ")
}

// AddMembers adds devices to a group. HandleMessage applies the answers.
func (s *Service) AddMembers(id int, devices []string) error {
	if len(devices) == 0 {
		return fmt.Errorf("%w: choose at least one device", ErrInvalid)
	}
	for _, device := range devices {
		if d, _, ok := s.store.Device(device); !ok {
			return ErrUnknownDevice
		} else if !d.CanJoinGroups() {
			return fmt.Errorf("%w: %s cannot be added to a group", ErrInvalid, label(d))
		}
	}
	return s.groupAction(id, state.AddMembers, func(state.Group) string {
		return s.eachDevice(devices, func(device string) error {
			_, err := s.askDevice(device, func(r tasmota.Receiver) tasmota.Command { return r.AddGroup(id) },
				tasmota.GroupAnswer{Kind: tasmota.GroupAdded, Group: id})
			return err
		})
	})
}

// RemoveMember removes a device from a group.
func (s *Service) RemoveMember(id int, device string) error {
	if group, ok := s.store.Group(id); ok && !group.Has(device) {
		return ErrUnknownDevice
	}
	return s.groupAction(id, state.RemoveMember, func(state.Group) string { return s.leaveGroup(id, []string{device}) })
}

// RemoveGroup removes all devices from a group and then the group itself. It
// stays with the devices that did not answer: they would still follow it.
func (s *Service) RemoveGroup(id int) error {
	return s.groupAction(id, state.RemoveGroup, func(group state.Group) string {
		problem := s.leaveGroup(id, group.Members)
		if group, ok := s.store.Group(id); ok && len(group.Members) == 0 {
			s.store.DeleteGroup(id)
		}
		return problem
	})
}

func (s *Service) leaveGroup(id int, devices []string) string {
	return s.eachDevice(devices, func(device string) error {
		if _, _, known := s.store.Device(device); !known { // nobody can ask it any more
			s.store.RemoveMember(id, device)
			return nil
		}
		_, err := s.askDevice(device, func(r tasmota.Receiver) tasmota.Command { return r.RemoveGroup(id) },
			tasmota.GroupAnswer{Kind: tasmota.GroupRemoved, Group: id})
		return err
	})
}

// StoreScene makes the devices of a group remember their current state as a
// new scene, or as the given one if scene is not 0.
func (s *Service) StoreScene(id, scene int, name string) error {
	group, ok := s.store.Group(id)
	if !ok {
		return ErrUnknownGroup
	}
	if scene != 0 {
		stored, ok := findScene(group, scene)
		if !ok {
			return errNoScene
		}
		name = stored.Name
	} else if err := tasmota.CheckLabel(name); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if len(s.sceneDevices(group)) == 0 {
		return fmt.Errorf("%w: the group has no device that can store a scene", ErrInvalid)
	}
	return s.groupAction(id, state.StoreScene, func(group state.Group) string {
		devices, number, problem := s.sceneDevices(group), scene, ""
		if number == 0 {
			// Other programs may have stored scenes that are not known here.
			var answered []string
			problem = s.eachDevice(devices, func(device string) error {
				err := s.readScenes(device, id)
				if err == nil {
					answered = append(answered, device)
				}
				return err
			})
			if devices = answered; len(devices) == 0 {
				return problem
			}
			if number = s.freeScene(id); number == 0 {
				return "The group has too many scenes."
			}
		}
		stored := s.eachDevice(devices, func(device string) error {
			_, err := s.askDevice(device, func(r tasmota.Receiver) tasmota.Command { return r.StoreScene(id, number) },
				tasmota.GroupAnswer{Kind: tasmota.SceneStored, Group: id, Scene: number})
			if err == nil {
				s.store.NameScene(id, number, name)
			}
			return err
		})
		return strings.TrimSpace(problem + " " + stored)
	})
}

// sceneDevices are the known members of a group that can store scenes.
func (s *Service) sceneDevices(group state.Group) []string {
	return slices.DeleteFunc(slices.Clone(group.Members), func(id string) bool {
		device, _, ok := s.store.Device(id)
		return !ok || !device.CanStoreScenes()
	})
}

func (s *Service) freeScene(group int) int {
	known, _ := s.store.Group(group)
	for id := tasmota.MinScene; id <= tasmota.MaxScene; id++ {
		if !slices.ContainsFunc(known.Scenes, func(s state.Scene) bool { return s.ID == id }) {
			return id
		}
	}
	return 0
}

// readScenes asks a device which scenes it has stored for a group.
func (s *Service) readScenes(device string, group int) error {
	answer, err := s.askDevice(device, func(r tasmota.Receiver) tasmota.Command { return r.GetScenes(group) },
		tasmota.GroupAnswer{Kind: tasmota.SceneList, Group: group})
	if err == nil {
		s.store.SetScenesOf(device, group, answer.Numbers)
	}
	return err
}

// findScene returns a scene of a group.
func findScene(group state.Group, id int) (state.Scene, bool) {
	i := slices.IndexFunc(group.Scenes, func(s state.Scene) bool { return s.ID == id })
	if i < 0 {
		return state.Scene{}, false
	}
	return group.Scenes[i], true
}

// RecallScene restores a scene in all devices of a group that have stored it.
// The bridge does not ask for the new values then, so it is done here. The
// answers show the new state; whether it is that of the scene is not known.
func (s *Service) RecallScene(id, scene int) error {
	return s.sceneAction(id, scene, state.RecallScene, func(stored state.Scene) string {
		to := tasmota.ToGroup(id)
		read := to.Read("Power")
		problem := s.askGroup(stored.Members, state.Device.Switchable, to.RecallScene(id, scene), &read,
			func(report tasmota.DeviceReport) (reported, ok bool) { return report.Power != nil, report.Power != nil })
		if problem != "" {
			return problem
		}
		for _, value := range []struct {
			attribute string
			concerned func(state.Device) bool
			reported  func(tasmota.DeviceReport) bool
		}{
			{"Dimmer", state.Device.Dimmable, func(r tasmota.DeviceReport) bool { return r.Dimmer != nil }},
			{"CT", state.Device.HasColorTemperature, func(r tasmota.DeviceReport) bool { return r.CT != nil }},
		} {
			if slices.ContainsFunc(stored.Members, func(id string) bool {
				device, _, ok := s.store.Device(id)
				return ok && value.concerned(device)
			}) {
				// The devices have answered already: a missing value is no failure.
				_ = s.askGroup(stored.Members, value.concerned, to.Read(value.attribute), nil,
					func(r tasmota.DeviceReport) (reported, ok bool) { return value.reported(r), value.reported(r) })
			}
		}
		return ""
	})
}

// RemoveScene deletes a scene from all devices that have stored it.
func (s *Service) RemoveScene(id, scene int) error {
	return s.sceneAction(id, scene, state.RemoveScene, func(stored state.Scene) string {
		return s.eachDevice(stored.Members, func(device string) error {
			if _, _, known := s.store.Device(device); !known {
				s.store.ForgetScene(id, scene, device)
				return nil
			}
			_, err := s.askDevice(device, func(r tasmota.Receiver) tasmota.Command { return r.RemoveScene(id, scene) },
				tasmota.GroupAnswer{Kind: tasmota.SceneRemoved, Group: id, Scene: scene})
			return err
		})
	})
}

func (s *Service) sceneAction(id, scene int, kind state.CommandKind, run func(state.Scene) string) error {
	group, ok := s.store.Group(id)
	if !ok {
		return ErrUnknownGroup
	}
	if _, ok := findScene(group, scene); !ok {
		return errNoScene
	}
	return s.groupAction(id, kind, func(group state.Group) string {
		stored, ok := findScene(group, scene)
		if !ok {
			return ""
		}
		return run(stored)
	})
}

// ReadGroups asks all devices for their groups and scenes, which other
// programs can change too.
func (s *Service) ReadGroups() error {
	if !s.store.Bridge().Controllable() {
		return ErrUnavailable
	}
	if !s.store.BeginGroupsRead() {
		return ErrBusy
	}
	go func() {
		var devices []string
		for _, device := range s.store.Snapshot().Devices {
			if device.CanJoinGroups() {
				devices = append(devices, device.ID)
			}
		}
		problem := s.eachDevice(devices, func(device string) error {
			answer, err := s.askDevice(device, tasmota.Receiver.GetGroups, tasmota.GroupAnswer{Kind: tasmota.GroupList})
			if err != nil {
				return err
			}
			s.store.SetGroupsOf(device, answer.Numbers)
			if d, _, ok := s.store.Device(device); !ok || !d.CanStoreScenes() {
				return nil
			}
			for _, group := range answer.Numbers {
				if tasmota.ValidGroup(group) {
					if err := s.readScenes(device, group); err != nil {
						return err
					}
				}
			}
			return nil
		})
		s.store.EndGroupsRead(problem)
		signal(s.unsavedGroups)
	}()
	return nil
}
