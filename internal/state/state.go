// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package state holds the last reported state of the bridge and its devices.
// It has no network access and hands out copies only.
package state

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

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
	Name string // the Tasmota topic
	// DeviceName is the DeviceName setting of the bridge; empty if it has none
	// or has not reported it yet.
	DeviceName string
	// Network is empty until the bridge has reported it.
	Network         tasmota.Network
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
	Pairing Pairing
	// IEEEAddress is its address in the Zigbee network; empty while unknown.
	IEEEAddress string
}

// Pairing says whether new devices can join.
type Pairing struct {
	Open bool
	// Until is when the bridge closes the network by itself.
	Until time.Time
	// Found are the ids of the devices that joined or came back since the
	// network was opened last.
	Found   []string
	Command CommandStatus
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

// CommandKind is what a command changes.
type CommandKind string

const (
	Power   CommandKind = "power"
	Dimmer  CommandKind = "dimmer"
	CT      CommandKind = "color-temperature"
	Name    CommandKind = "name"
	Refresh CommandKind = "refresh"
	Probe   CommandKind = "probe"
	Join    CommandKind = "pairing"
	Remove  CommandKind = "remove"
	Light   CommandKind = "light-type"
	// The next two are about any attribute of a device.
	ReadAttribute  CommandKind = "read-attribute"
	WriteAttribute CommandKind = "write-attribute"
	// The next ones are about the reports and bindings a device keeps.
	ReadReporting CommandKind = "read-reporting"
	SetReporting  CommandKind = "set-reporting"
	ReadBindings  CommandKind = "read-bindings"
	Bind          CommandKind = "bind"
	Unbind        CommandKind = "unbind"
	// The others are commands for groups.
	AddMembers   CommandKind = "add-members"
	RemoveMember CommandKind = "remove-member"
	StoreScene   CommandKind = "store-scene"
	RecallScene  CommandKind = "recall-scene"
	RemoveScene  CommandKind = "remove-scene"
	RemoveGroup  CommandKind = "remove-group"
	ReadGroups   CommandKind = "read-groups"
)

// CommandStatus is the last command for a device, a group or for pairing.
type CommandStatus struct {
	Kind  CommandKind
	Phase CommandPhase
	Error string
}

// Clusters are the clusters of an endpoint ("0x0006").
type Clusters struct {
	Input  []string `json:"input"`
	Output []string `json:"output"`
}

// Endpoint is one endpoint of a device. Clusters is nil until a probe or the
// pairing has reported them. Never change it, it is shared between copies.
type Endpoint struct {
	ID       int
	Clusters *Clusters
}

// ClusterTable holds the clusters by IEEE address and endpoint. The bridge
// does not keep them, so they are stored in a file.
type ClusterTable map[string]map[int]Clusters

func (t ClusterTable) clone() ClusterTable {
	copied := ClusterTable{}
	for ieee, endpoints := range t {
		copied[ieee] = maps.Clone(endpoints)
	}
	return copied
}

// Value is the last reported value of an attribute.
type Value struct {
	tasmota.Value
	// At is when the device reported it; zero if it is from the memory of the
	// bridge.
	At time.Time
}

// maxValues limits the values of a device, which come from outside.
const maxValues = 200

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
	Endpoints    []Endpoint // sorted by ID
	Power        *bool
	Dimmer       *int // 0 to 254
	CT           *int // mired
	// Values are all reported values, sorted by endpoint and name. Never change
	// them, they are shared.
	Values      []Value
	LinkQuality *int
	Light       *int // light type, see tasmota.DeviceReport
	Reachable   *bool
	// Reporting is what the device said about its reports, sorted by target.
	// Never change it, it is shared.
	Reporting []Reporting
	// Bindings is nil until they have been read. Never change it, it is shared.
	Bindings *Bindings
	Command  CommandStatus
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
	Groups  []Group  // sorted by name
	// GroupsRead is the last command that read the groups from the devices.
	GroupsRead CommandStatus
	// Revision grows with every change, also across restarts, so a browser
	// can drop a late answer that is older than what it shows.
	Revision uint64
}

// Change says what is different after an update.
type Change struct {
	Bridge  bool
	Pairing bool
	Groups  bool     // any group
	Map     bool     // the network map
	Devices []string // ids of changed, new and removed devices
	Removed []string // ids of devices that a user has removed
}

// Store holds the state of one bridge; safe for concurrent use.
type Store struct {
	notify func(Change)

	mu       sync.Mutex
	bridge   Bridge
	devices  map[string]*Device // by ID
	clusters ClusterTable
	groups   map[int]*Group
	// groupsRead is the command that reads all groups; no other command for
	// groups can run meanwhile.
	groupsRead CommandStatus
	networkMap NetworkMap
	revision   uint64 // see Snapshot
}

// New returns a state without devices. clusters and groups are the known ones
// from the last run. notify is called after every change, without locks held; nil is
// allowed.
func New(bridgeName string, clusters ClusterTable, groups GroupTable, notify func(Change)) *Store {
	if notify == nil {
		notify = func(Change) {}
	}
	return &Store{notify: notify, bridge: Bridge{Name: bridgeName}, devices: map[string]*Device{}, clusters: clusters.clone(),
		groups: groups.load(),
		// Larger than all revisions of the last run, which open pages still show.
		revision: uint64(time.Now().UnixMilli())}
}

// Snapshot returns a copy of the state.
func (s *Store) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot := Snapshot{Bridge: s.copyBridge(), Groups: s.copyGroups(), GroupsRead: s.groupsRead, Revision: s.revision}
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
	bridge.Pairing.Found = slices.Clone(bridge.Pairing.Found)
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
		s.revision++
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
	return options && a.Name == b.Name && a.DeviceName == b.DeviceName && a.Network == b.Network && a.IEEEAddress == b.IEEEAddress && a.BrokerConnected == b.BrokerConnected && a.BrokerError == b.BrokerError &&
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
			s.revision++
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
	device.Endpoints = s.endpoints(device, report.Endpoints)
	merge(&device.Power, report.Power)
	merge(&device.Dimmer, report.Dimmer)
	merge(&device.CT, report.CT)
	device.Values = mergeValues(device.Values, report)
	merge(&device.Light, report.Light)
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

// mergeValues returns the known values with the reported ones. The memory of
// the bridge does not replace the time of a value it only repeats.
func mergeValues(known []Value, report tasmota.DeviceReport) []Value {
	if len(report.Values) == 0 {
		return known
	}
	var at time.Time
	if report.Live {
		at = time.Now()
	}
	values := slices.Clone(known)
	for _, value := range report.Values {
		i, found := slices.BinarySearchFunc(values, value, func(a Value, b tasmota.Value) int {
			return cmp.Or(cmp.Compare(a.Endpoint, b.Endpoint), cmp.Compare(a.Name, b.Name))
		})
		switch {
		case !found && len(values) < maxValues:
			values = slices.Insert(values, i, Value{value, at})
		case found && (report.Live || values[i].Text != value.Text):
			values[i] = Value{value, at}
		}
	}
	return values
}

// endpoints returns the known endpoints of a device and the reported ones,
// with their clusters.
func (s *Store) endpoints(device *Device, reported []int) []Endpoint {
	clusters := s.clusters[device.IEEEAddress]
	ids := slices.Concat(reported, slices.Collect(maps.Keys(clusters)))
	for _, endpoint := range device.Endpoints {
		ids = append(ids, endpoint.ID)
	}
	slices.Sort(ids)
	var endpoints []Endpoint
	for _, id := range slices.Compact(ids) {
		endpoint := Endpoint{ID: id}
		if known, ok := clusters[id]; ok {
			endpoint.Clusters = &known
		}
		endpoints = append(endpoints, endpoint)
	}
	return endpoints
}

// SetClusters stores the clusters of an endpoint. It returns false if the
// IEEE address of the device is not known: clusters are stored by it.
func (s *Store) SetClusters(report tasmota.ClusterReport) bool {
	s.mu.Lock()
	device := s.byShort(report.ShortAddress)
	if device == nil || !device.Complete() {
		s.mu.Unlock()
		return false
	}
	if s.clusters[device.ID] == nil {
		s.clusters[device.ID] = map[int]Clusters{}
	}
	s.clusters[device.ID][report.Endpoint] = Clusters{Input: slices.Clone(report.Input), Output: slices.Clone(report.Output)}
	before := *device
	device.Endpoints = s.endpoints(device, nil)
	var changed []string
	if !sameDevice(before, *device) {
		s.touch(device)
		changed = append(changed, device.ID)
	}
	s.mu.Unlock()
	s.changed(changed)
	return true
}

// Remove forgets a device with its clusters and groups.
func (s *Store) Remove(id string) {
	s.mu.Lock()
	_, ok := s.devices[id]
	delete(s.devices, id)
	delete(s.clusters, id)
	grouped := false
	for _, group := range s.groups {
		if group.leave(id) {
			grouped = true
		}
	}
	s.revision++
	s.mu.Unlock()
	if ok {
		s.notify(Change{Devices: []string{id}, Removed: []string{id}, Groups: grouped})
	}
}

// Clusters returns a copy of all known clusters.
func (s *Store) Clusters() ClusterTable {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clusters.clone()
}

// Rename applies a name stored by the bridge.
func (s *Store) Rename(ref tasmota.DeviceRef) {
	s.mu.Lock()
	var changed []string
	if device := s.byShort(ref.ShortAddress); device != nil && device.Name != ref.Name {
		device.Name = ref.Name
		s.touch(device)
		changed = append(changed, device.ID)
	}
	s.mu.Unlock()
	s.changed(changed)
}

// UpdatePairing changes the pairing state.
func (s *Store) UpdatePairing(change func(*Pairing)) {
	s.mu.Lock()
	change(&s.bridge.Pairing)
	s.revision++
	s.mu.Unlock()
	s.notify(Change{Pairing: true})
}

// BeginPairingCommand marks pairing as busy; false if it is already.
func (s *Store) BeginPairingCommand() (ok bool) {
	s.UpdatePairing(func(p *Pairing) {
		if ok = p.Command.Phase != Running; ok {
			p.Command = CommandStatus{Kind: Join, Phase: Running}
		}
	})
	return ok
}

// EndPairingCommand records the result of the command; "" means success.
func (s *Store) EndPairingCommand(problem string) {
	s.UpdatePairing(func(p *Pairing) { p.Command = finished(Join, problem) })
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
		sameValue(a.Dimmer, b.Dimmer) && sameValue(a.CT, b.CT) && slices.EqualFunc(a.Endpoints, b.Endpoints, sameEndpoint) &&
		slices.Equal(a.Values, b.Values) && slices.Equal(a.Reporting, b.Reporting) && a.Bindings == b.Bindings &&
		sameValue(a.Light, b.Light) && sameValue(a.LinkQuality, b.LinkQuality) && sameValue(a.Reachable, b.Reachable)
}

func sameEndpoint(a, b Endpoint) bool {
	if a.ID != b.ID || (a.Clusters == nil) != (b.Clusters == nil) {
		return false
	}
	return a.Clusters == nil || slices.Equal(a.Clusters.Input, b.Clusters.Input) && slices.Equal(a.Clusters.Output, b.Clusters.Output)
}

func sameValue[T comparable](a, b *T) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}

// BeginCommand marks a device as busy; false if it is unknown or already busy.
func (s *Store) BeginCommand(id string, kind CommandKind) bool {
	s.mu.Lock()
	device, ok := s.devices[id]
	if !ok || device.Command.Phase == Running {
		s.mu.Unlock()
		return false
	}
	device.Command = CommandStatus{Kind: kind, Phase: Running}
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
		device.Command = finished(device.Command.Kind, problem)
		s.touch(device)
	}
	s.mu.Unlock()
	if ok {
		s.changed([]string{id})
	}
}

func finished(kind CommandKind, problem string) CommandStatus {
	if problem == "" {
		return CommandStatus{Kind: kind}
	}
	return CommandStatus{Kind: kind, Phase: Failed, Error: problem}
}

func (s *Store) changed(ids []string) {
	if len(ids) > 0 {
		s.notify(Change{Devices: ids})
	}
}
