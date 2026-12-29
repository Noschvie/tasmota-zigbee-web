// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package state holds the last reported state of the bridge and its devices.
// It has no network access and hands out copies only.
package state

import (
	"cmp"
	"slices"
	"strings"
	"sync"

	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// Presence is the last will of the bridge.
type Presence int

const (
	PresenceUnknown Presence = iota // no last will received on this connection
	Online
	Offline
)

// Bridge is the state of the broker connection and the bridge.
type Bridge struct {
	Name            string
	BrokerConnected bool
	// BrokerError is why the broker is not connected or not subscribed.
	BrokerError string
	Presence    Presence
	// Ready is true once the bridge has answered with its device list.
	Ready bool
	// Problem is why the device list could not be read.
	Problem string
	// Options are Tasmota options that are on and not supported ("SetOption83").
	Options []string
}

// Controllable reports whether commands can be sent.
func (b Bridge) Controllable() bool {
	return b.BrokerConnected && b.BrokerError == "" && b.Presence == Online && b.Ready
}

// CommandPhase is the progress of the last command for a device.
type CommandPhase int

const (
	Idle CommandPhase = iota // no command yet, or the last one succeeded
	Running
	Failed
)

// CommandStatus is the last command for a device.
type CommandStatus struct {
	Phase CommandPhase
	Error string
}

// Device is the last reported state of a device. Nil means not reported.
type Device struct {
	// ID is the IEEE address, or the short address while the IEEE address is
	// unknown; such a device cannot be controlled.
	ID           string
	ShortAddress string
	IEEEAddress  string
	Name         string
	Model        string
	Manufacturer string
	Power        *bool
	LinkQuality  *int
	Reachable    *bool
	Command      CommandStatus
	// Revision grows with every change that affects how the device is shown,
	// so a browser can drop a late answer that is older than what it shows.
	Revision uint64
}

// Complete reports whether the device can be controlled.
func (d Device) Complete() bool { return d.IEEEAddress != "" }

// Snapshot is a consistent copy of everything.
type Snapshot struct {
	Bridge  Bridge
	Devices []Device // sorted by name
}

// Change says what is different after an update.
type Change struct {
	Bridge  bool
	Devices []string // ids of changed, new and removed devices
}

// Store holds the state of one bridge; safe for concurrent use.
type Store struct {
	notify func(Change)

	mu       sync.Mutex
	bridge   Bridge
	devices  map[string]*Device // by ID
	revision uint64
}

// New returns an empty state. notify is called after every change, without
// locks held; nil is allowed.
func New(bridgeName string, notify func(Change)) *Store {
	if notify == nil {
		notify = func(Change) {}
	}
	return &Store{notify: notify, bridge: Bridge{Name: bridgeName}, devices: map[string]*Device{}}
}

// Snapshot returns a copy of the state.
func (s *Store) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot := Snapshot{Bridge: s.copyBridge()}
	for _, device := range s.devices {
		snapshot.Devices = append(snapshot.Devices, *device)
	}
	slices.SortFunc(snapshot.Devices, func(a, b Device) int {
		return cmp.Or(
			cmp.Compare(strings.ToLower(cmp.Or(a.Name, a.ShortAddress)), strings.ToLower(cmp.Or(b.Name, b.ShortAddress))),
			cmp.Compare(a.ID, b.ID))
	})
	return snapshot
}

// Device returns a copy of a device and the bridge state at the same moment.
func (s *Store) Device(id string) (Device, Bridge, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	device, ok := s.devices[id]
	if !ok {
		return Device{}, s.copyBridge(), false
	}
	return *device, s.copyBridge(), true
}

// Bridge returns a copy of the bridge state.
func (s *Store) Bridge() Bridge {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.copyBridge()
}

func (s *Store) copyBridge() Bridge {
	bridge := s.bridge
	bridge.Options = slices.Clone(bridge.Options)
	return bridge
}

// UpdateBridge changes the bridge state. The rows of all devices depend on
// it (locked while offline), so all revisions grow.
func (s *Store) UpdateBridge(change func(*Bridge)) {
	s.mu.Lock()
	before := s.copyBridge()
	change(&s.bridge)
	changed := !equal(before, s.bridge)
	if changed {
		for _, device := range s.devices {
			s.touch(device)
		}
	}
	s.mu.Unlock()
	if changed {
		s.notify(Change{Bridge: true})
	}
}

func equal(a, b Bridge) bool {
	options := slices.Equal(a.Options, b.Options)
	return options && a.Name == b.Name && a.BrokerConnected == b.BrokerConnected && a.BrokerError == b.BrokerError &&
		a.Presence == b.Presence && a.Ready == b.Ready && a.Problem == b.Problem
}

func (s *Store) touch(device *Device) {
	s.revision++
	device.Revision = s.revision
}

// SetDeviceList applies the bridge's list: new devices are added, devices
// that are not in it are removed.
func (s *Store) SetDeviceList(list []tasmota.DeviceRef) {
	s.mu.Lock()
	var changed []string
	listed := map[string]bool{}
	for _, ref := range list {
		listed[ref.ShortAddress] = true
		device := s.byShort(ref.ShortAddress)
		if device == nil {
			device = &Device{ID: ref.ShortAddress, ShortAddress: ref.ShortAddress, Name: ref.Name}
			s.devices[device.ID] = device
		} else if device.Name == ref.Name {
			continue
		}
		device.Name = ref.Name // also empty: the name was removed
		s.touch(device)
		changed = append(changed, device.ID)
	}
	for id, device := range s.devices {
		if !listed[device.ShortAddress] {
			delete(s.devices, id)
			changed = append(changed, id)
		}
	}
	s.mu.Unlock()
	s.changed(changed)
}

// Report merges what a message says about a device; values that are not in
// the report stay. It returns false if the bridge has to be asked for the
// device, because its IEEE address is not known yet.
func (s *Store) Report(report tasmota.DeviceReport) (complete bool) {
	s.mu.Lock()
	var changed []string
	device := s.find(report)
	if device == nil {
		device = &Device{ID: cmp.Or(report.IEEEAddress, report.ShortAddress)}
		s.devices[device.ID] = device
	}
	before := *device
	if report.IEEEAddress != "" && device.ID != report.IEEEAddress {
		// The IEEE address became known: it is the id from now on.
		changed = append(changed, device.ID)
		delete(s.devices, device.ID)
		device.ID = report.IEEEAddress
		s.devices[device.ID] = device
	}
	// A short address belongs to one device only; after a re-join the bridge
	// may have given it to another one.
	if other := s.byShort(report.ShortAddress); other != nil && other != device {
		delete(s.devices, other.ID)
		changed = append(changed, other.ID)
	}
	device.ShortAddress = report.ShortAddress
	device.IEEEAddress = cmp.Or(report.IEEEAddress, device.IEEEAddress)
	device.Name = cmp.Or(report.Name, device.Name)
	device.Model = cmp.Or(report.Model, device.Model)
	device.Manufacturer = cmp.Or(report.Manufacturer, device.Manufacturer)
	merge(&device.Power, report.Power)
	merge(&device.LinkQuality, report.LinkQuality)
	merge(&device.Reachable, report.Reachable)
	if before.Revision == 0 || !sameDevice(before, *device) {
		s.touch(device)
		changed = append(changed, device.ID)
	}
	complete = device.Complete()
	s.mu.Unlock()
	s.changed(changed)
	return complete
}

// find returns the device of a report. The IEEE address decides; the short
// address only counts if it does not belong to another IEEE address.
func (s *Store) find(report tasmota.DeviceReport) *Device {
	if report.IEEEAddress != "" {
		if device := s.devices[report.IEEEAddress]; device != nil {
			return device
		}
	}
	device := s.byShort(report.ShortAddress)
	if device != nil && report.IEEEAddress != "" && device.IEEEAddress != "" {
		return nil
	}
	return device
}

func (s *Store) byShort(short string) *Device {
	for _, device := range s.devices {
		if device.ShortAddress == short {
			return device
		}
	}
	return nil
}

func merge[T any](target **T, value *T) {
	if value != nil {
		copied := *value
		*target = &copied
	}
}

func sameDevice(a, b Device) bool {
	return a.ID == b.ID && a.ShortAddress == b.ShortAddress && a.IEEEAddress == b.IEEEAddress && a.Name == b.Name &&
		a.Model == b.Model && a.Manufacturer == b.Manufacturer && sameValue(a.Power, b.Power) &&
		sameValue(a.LinkQuality, b.LinkQuality) && sameValue(a.Reachable, b.Reachable)
}

func sameValue[T comparable](a, b *T) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}

// BeginCommand marks a device as busy; false if it is unknown or already busy.
func (s *Store) BeginCommand(id string) bool {
	s.mu.Lock()
	device, ok := s.devices[id]
	if !ok || device.Command.Phase == Running {
		s.mu.Unlock()
		return false
	}
	device.Command = CommandStatus{Phase: Running}
	s.touch(device)
	s.mu.Unlock()
	s.changed([]string{id})
	return true
}

// EndCommand records the result of the command; "" means success.
func (s *Store) EndCommand(id, problem string) {
	s.mu.Lock()
	device, ok := s.devices[id]
	if ok {
		device.Command = CommandStatus{}
		if problem != "" {
			device.Command = CommandStatus{Phase: Failed, Error: problem}
		}
		s.touch(device)
	}
	s.mu.Unlock()
	if ok {
		s.changed([]string{id})
	}
}

func (s *Store) changed(ids []string) {
	if len(ids) > 0 {
		s.notify(Change{Devices: ids})
	}
}
