// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package knx

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/commands"
	"github.com/noschvie/tasmota-zigbee-web/internal/config"
	"github.com/noschvie/tasmota-zigbee-web/internal/live"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// Data types of the group addresses.
const (
	dptSwitch     = "1.001"
	dptBrightness = "5.001"
	dptDimming    = "3.007"
	dptContact    = "1.019"
)

// Commands are the actions a telegram can start.
type Commands interface {
	Power(id string, power tasmota.Power) error
	Dimmer(id string, percent int) error
	// Dim moves the brightness by at most percent, until DimStop.
	Dim(id string, up bool, percent int) error
	DimStop(id string) error
}

// Bridge is a Zigbee bridge whose devices can be linked.
type Bridge struct {
	// Name is unique.
	Name     string
	State    *state.Store
	Commands Commands
	Live     *live.Hub
	// Links are the known links, Save stores them after a change.
	Links Links
	Save  func(Links) error
}

// Dependencies of the module.
type Dependencies struct {
	Bridges []Bridge
	Logger  *slog.Logger
}

// timing are durations that tests shorten.
type timing struct {
	retryMin, retryMax time.Duration // between attempts to connect or to send a status
	resync             time.Duration // until addresses without a telegram are tried again
	// maxAge is the age of a telegram from which on it is not carried out any
	// more, maxWait how long it waits for another command of the device.
	maxAge, maxWait time.Duration
}

// Module links the devices of all bridges with group addresses: there is one
// connection to the gateway, and an address can be used across the bridges.
// Create it with New; Of gives access to the links of one bridge.
type Module struct {
	Logger  *slog.Logger
	bridges map[string]Bridge
	client  *client
	timing  timing

	telegrams chan struct{} // a telegram has to be carried out
	relinked  chan struct{} // links have changed
	outdated  chan struct{} // a status may have to be sent

	saving sync.Mutex // held while links are changed

	listing  sync.Mutex // held while the gateway is asked for all datapoints
	listed   []Datapoint
	listedAt time.Time

	mu        sync.Mutex
	links     links
	addresses map[string]*address // of all links
	pending   map[device]request
	dims      map[device]dimming // waiting like pending
	dropped   map[device]string  // why the last telegram of a device was not carried out
	sent      map[string]string  // the last status by address
	status    Status
}

// address is what is known about a group address.
type address struct {
	point    datapoint // without ID until the gateway was asked
	followed bool
	problem  string
	value    string // last telegram or status
	at       time.Time
	stamp    string // time stamp of the last telegram, from the gateway
}

// request is what a telegram asks for. Only the last one of a device counts.
type request struct {
	on      bool
	percent int // 0: only switch
	since   time.Time
}

// dimming is a telegram of a push button that is held down or let go.
type dimming struct {
	up      bool
	percent int // of the whole range; 0: stop
	since   time.Time
}

// Status is the state of the connection to the gateway.
type Status struct {
	Connected                bool
	Problem                  string
	LastTelegram, LastStatus time.Time // zero if never
	Linked                   int       // number of devices of the bridge
}

// AddressStatus describes a group address of a link.
type AddressStatus struct {
	Address string
	Title   string // from the ETS project
	Problem string
	// Waiting is true for an address whose telegrams cannot be followed yet,
	// because the gateway has not seen any.
	Waiting bool
	Value   string // last telegram or status, "" if none
	At      time.Time
}

// LinkStatus is the link of a device with the state of its addresses.
type LinkStatus struct {
	Link                                                 Link
	SwitchState, SwitchStatusState                       AddressStatus
	BrightnessState, BrightnessStatusState, DimmingState AddressStatus
	ContactState, HousingState                           AddressStatus
	// Dropped says why the last telegram was not carried out.
	Dropped string
}

// New returns the module. It works while Run is running.
func New(cfg config.KNXConfig, deps Dependencies) *Module {
	m := &Module{Logger: deps.Logger, bridges: map[string]Bridge{}, client: newClient(cfg), links: links{},
		timing: timing{retryMin: 2 * time.Second, retryMax: time.Minute, resync: 30 * time.Second,
			maxAge: time.Minute, maxWait: 10 * time.Second},
		telegrams: make(chan struct{}, 1), relinked: make(chan struct{}, 1), outdated: make(chan struct{}, 1),
		addresses: map[string]*address{}, pending: map[device]request{}, dims: map[device]dimming{}, dropped: map[device]string{}, sent: map[string]string{},
		status: Status{Problem: "Connecting…"}}
	for _, bridge := range deps.Bridges {
		m.bridges[bridge.Name] = bridge
		for id, link := range bridge.Links {
			m.links[device{bridge.Name, id}] = link
		}
	}
	m.collectAddresses()
	return m
}

// collectAddresses updates addresses after a change of links; mu is held or
// not needed yet.
func (m *Module) collectAddresses() {
	used := map[string]*address{}
	for _, link := range m.links {
		for _, a := range link.all() {
			used[a] = cmp.Or(m.addresses[a], used[a], &address{})
		}
	}
	m.addresses = used
}

// BridgeLinks are the links of the devices of one bridge.
type BridgeLinks struct {
	module *Module
	bridge string
}

// Of returns the links of a bridge.
func (m *Module) Of(bridge string) BridgeLinks { return BridgeLinks{m, bridge} }

// Status returns the state of the connection.
func (b BridgeLinks) Status() Status {
	b.module.mu.Lock()
	defer b.module.mu.Unlock()
	status := b.module.status
	status.Linked = len(b.module.links.of(b.bridge))
	return status
}

// Link returns the link of a device.
func (b BridgeLinks) Link(id string) LinkStatus { return b.module.link(device{b.bridge, id}) }

// SetLink changes the link of a device and stores it; an empty one removes it.
// The datapoints are looked up again by their addresses.
func (b BridgeLinks) SetLink(id string, link Link) error {
	return b.module.setLink(device{b.bridge, id}, link)
}

// Datapoints returns the group addresses of the gateway that contain every
// word of a search in their name or data type, or begin with it.
func (b BridgeLinks) Datapoints(ctx context.Context, search string) ([]Datapoint, error) {
	return b.module.datapoints(ctx, search)
}

func (m *Module) link(id device) LinkStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	link := m.links[id]
	describe := func(name string, command bool) AddressStatus {
		a := m.addresses[name]
		if a == nil {
			return AddressStatus{Address: name}
		}
		return AddressStatus{Address: name, Title: a.point.Attributes.Title, Problem: a.problem, Value: a.value, At: a.at,
			Waiting: command && m.status.Connected && a.problem == "" && a.point.ID != "" && !a.followed}
	}
	return LinkStatus{Link: link, Dropped: m.dropped[id],
		SwitchState: describe(link.Switch.Address, true), SwitchStatusState: describe(link.SwitchStatus.Address, false),
		BrightnessState: describe(link.Brightness.Address, true), BrightnessStatusState: describe(link.BrightnessStatus.Address, false),
		DimmingState: describe(link.Dimming.Address, true),
		ContactState: describe(link.Contact.Address, false), HousingState: describe(link.Housing.Address, false)}
}

func (m *Module) setLink(id device, link Link) error {
	link, err := link.normalize()
	if err != nil {
		return fmt.Errorf("%w: %w", commands.ErrInvalid, err)
	}
	if _, _, ok := m.device(id); !ok && link != (Link{}) {
		return commands.ErrUnknownDevice
	}
	m.saving.Lock()
	defer m.saving.Unlock()
	m.mu.Lock()
	links := maps.Clone(m.links)
	m.mu.Unlock()
	for {
		a, other := links.conflict(id, link)
		if a == "" {
			break
		}
		found, bridge, known := m.device(other)
		if !known && bridge.Ready { // the device was removed elsewhere
			delete(links, other)
			continue
		}
		return fmt.Errorf("%w: %s is already used by %s; an address for a status can have only one device", commands.ErrInvalid, a, cmp.Or(found.Name, other.id))
	}
	if link == (Link{}) {
		delete(links, id)
	} else {
		links[id] = link
	}
	if err := m.save(links); err != nil {
		return fmt.Errorf("the group addresses could not be saved: %w", err)
	}
	m.mu.Lock()
	m.links = links
	m.collectAddresses()
	for _, a := range link.status() { // send it again
		delete(m.sent, a)
	}
	delete(m.pending, id)
	delete(m.dims, id)
	delete(m.dropped, id)
	m.mu.Unlock()
	signal(m.relinked)
	signal(m.outdated)
	m.changed(id)
	return nil
}

func signal(wake chan<- struct{}) {
	select {
	case wake <- struct{}{}:
	default:
	}
}

// device asks the bridge for the state of a device. The bridge of a link is
// always one of the module.
func (m *Module) device(id device) (state.Device, state.Bridge, bool) {
	return m.bridges[id.bridge].State.Device(id.id)
}

func (m *Module) commands(id device) Commands { return m.bridges[id.bridge].Commands }

// save stores the links of the bridges for which they differ from the current
// ones; saving is held.
func (m *Module) save(all links) error {
	m.mu.Lock()
	before := m.links // replaced, never changed
	m.mu.Unlock()
	var failed error
	for name, bridge := range m.bridges {
		if links := all.of(name); !maps.Equal(links, before.of(name)) {
			failed = errors.Join(failed, bridge.Save(links))
		}
	}
	return failed
}

// changed tells the open pages of devices that something is new.
func (m *Module) changed(ids ...device) {
	changes := map[string][]string{}
	for _, d := range ids {
		changes[d.bridge] = append(changes[d.bridge], d.id)
	}
	for name, devices := range changes {
		m.bridges[name].Live.Publish(state.Change{Devices: devices})
	}
}

// linkedTo returns the devices with an address; mu is held.
func (m *Module) linkedTo(address string) []device {
	var ids []device
	for id, link := range m.links {
		if slices.Contains(link.all(), address) {
			ids = append(ids, id)
		}
	}
	return ids
}

// Run works until ctx ends.
func (m *Module) Run(ctx context.Context) error {
	var background sync.WaitGroup
	defer background.Wait()
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	for name, bridge := range m.bridges {
		changes, err := bridge.Live.Subscribe()
		if err != nil {
			return err
		}
		background.Go(func() {
			defer changes.Unsubscribe()
			m.watch(ctx, name, changes)
		})
	}
	background.Go(func() { m.listen(ctx) })
	background.Go(func() { m.sendStatus(ctx) })

	expiry := time.NewTicker(time.Second)
	defer expiry.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-m.telegrams:
		case <-expiry.C:
		}
		m.carryOut()
	}
}

// watch follows the changes of a bridge: removed devices lose their links, new
// values may have to be sent, and a device may be free for a waiting telegram.
func (m *Module) watch(ctx context.Context, bridge string, changes *live.Subscription) {
	for {
		select {
		case <-ctx.Done():
			return
		case _, open := <-changes.Wake:
			if !open {
				return // shutting down
			}
			for _, removed := range changes.Take().Removed {
				id := device{bridge, removed}
				if m.link(id).Link == (Link{}) {
					continue
				}
				if err := m.setLink(id, Link{}); err != nil {
					m.Logger.Error("the group addresses of a removed device are still stored", "device", id.id, "bridge", id.bridge, "error", err.Error())
				}
			}
			signal(m.outdated)
			signal(m.telegrams)
		}
	}
}

// listen keeps the connection to the gateway. The gateway closes it when its
// token expires, so a new one is opened before; telegrams in between would be
// lost otherwise.
func (m *Module) listen(ctx context.Context) {
	var current *session
	defer func() {
		if current != nil {
			current.close()
		}
	}()
	delay := m.timing.retryMin
	for ctx.Err() == nil {
		next, err := m.open(ctx)
		until := time.Now().Add(delay)
		if err == nil {
			if current != nil {
				current.close()
			}
			current, delay = next, m.timing.retryMin
			life := time.Until(next.expires)
			until = time.Now().Add(life - min(life/4, time.Minute))
			m.setConnected(true, "")
		} else {
			delay = min(2*delay, m.timing.retryMax)
			if ctx.Err() == nil {
				m.Logger.Warn("no connection to the KNX gateway", "url", m.client.URL.String(), "error", err.Error())
			}
			if current == nil {
				m.setConnected(false, sentence(err))
			}
		}
		if err := m.hold(ctx, current, until); err != nil && ctx.Err() == nil {
			m.Logger.Warn("connection to the KNX gateway lost", "error", err.Error())
			m.setConnected(false, sentence(err))
			current.close()
			current = nil
			_ = m.hold(ctx, nil, time.Now().Add(m.timing.retryMin))
		}
	}
}

func (m *Module) open(ctx context.Context) (*session, error) {
	s, err := m.client.connect(ctx, m.received)
	if err != nil {
		return nil, err
	}
	if err := m.follow(ctx, s, true); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

// hold follows new addresses until a point in time. It returns an error if
// the connection ends before; without a connection it only waits.
func (m *Module) hold(ctx context.Context, s *session, until time.Time) error {
	timer := time.NewTimer(time.Until(until))
	defer timer.Stop()
	resync := time.NewTicker(m.timing.resync)
	defer resync.Stop()
	var done <-chan struct{}
	if s != nil {
		done = s.done
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			return nil
		case <-done:
			return s.err
		case <-m.relinked:
		case <-resync.C:
		}
		if s != nil {
			if err := m.follow(ctx, s, false); err != nil && ctx.Err() == nil {
				m.Logger.Warn("group addresses could not be followed", "error", err.Error())
			}
		}
	}
}

// follow asks the gateway for unknown datapoints and subscribes to those that
// carry commands. all asks for all of them again: the ETS project in the
// gateway may have changed.
func (m *Module) follow(ctx context.Context, s *session, all bool) error {
	if err := m.resolve(ctx, all); err != nil {
		return err
	}
	m.mu.Lock()
	missing := map[string]bool{} // datapoints
	for _, link := range m.links {
		for _, name := range link.commands() {
			if id := m.addresses[name].point.ID; id != "" && !s.followed[id] {
				missing[id] = true
			}
		}
	}
	m.mu.Unlock()
	if len(missing) > 0 {
		if err := s.subscribe(ctx, slices.Sorted(maps.Keys(missing))); err != nil {
			return err
		}
	}
	var changed []device
	m.mu.Lock()
	for name, a := range m.addresses {
		if followed := s.followed[a.point.ID]; followed != a.followed {
			a.followed = followed
			changed = append(changed, m.linkedTo(name)...)
		}
	}
	m.mu.Unlock()
	m.changed(changed...)
	return nil
}

// resolve asks the gateway for the datapoints of the links, unless they are
// known and all is false. A link that only has an address gets its datapoint,
// and one whose datapoint has a new address gets that. The DatapointID is
// added to links of older versions when all is true.
func (m *Module) resolve(ctx context.Context, all bool) error {
	m.mu.Lock()
	answers := map[Ref]datapoint{}
	for _, link := range m.links {
		for _, ref := range link.refs() {
			if all || ref.ID == "" || m.addresses[ref.Address].point.ID != ref.ID {
				answers[*ref] = datapoint{}
			}
		}
	}
	m.mu.Unlock()
	if len(answers) == 0 {
		return nil
	}
	problems := map[Ref]string{}
	for ref := range answers {
		point, err := m.client.lookup(ctx, ref)
		if err != nil {
			if !errors.Is(err, errNoAddress) && !errors.Is(err, errNoDatapoint) {
				return err
			}
			problems[ref] = sentence(err)
		}
		answers[ref] = point
	}

	// The links may have changed meanwhile; new references wait for the next call.
	m.saving.Lock()
	defer m.saving.Unlock()
	m.mu.Lock()
	before := m.links // replaced, never changed
	m.mu.Unlock()
	links := links{}
	refs := map[Ref]Ref{} // new by old
	for id, link := range before {
		for _, ref := range link.refs() {
			old := *ref
			if point := answers[old]; point.ID != "" {
				*ref = Ref{ID: point.ID, DatapointID: point.Meta.DatapointID, Address: point.Meta.GA}
			}
			refs[old] = *ref
		}
		links[id] = link
	}
	if !maps.Equal(links, before) {
		if err := m.save(links); err != nil { // it can be found out again
			m.Logger.Warn("the KNX datapoints could not be saved", "error", err.Error())
		}
	}

	var changed []device
	m.mu.Lock()
	known := m.addresses
	m.links, m.addresses = links, map[string]*address{}
	for old, ref := range refs {
		if m.addresses[ref.Address] != nil && problems[old] != "" {
			continue // another link knows the datapoint with this address
		}
		a := *known[old.Address]
		if old.Address != ref.Address {
			m.Logger.Info("a KNX datapoint has a new group address", "old", old.Address, "new", ref.Address)
			delete(m.sent, old.Address)
			delete(m.sent, ref.Address)
		}
		if point, asked := answers[old]; asked {
			problem := cmp.Or(problems[old], m.wrongType(ref.Address, point.Meta.DPT))
			if point != a.point || problem != a.problem || old != ref {
				changed = append(changed, m.linkedTo(ref.Address)...)
			}
			a.point, a.problem = point, problem
		}
		m.addresses[ref.Address] = &a
	}
	m.mu.Unlock()
	if len(changed) > 0 {
		signal(m.outdated) // a status may have waited for its datapoint
	}
	m.changed(changed...)
	return nil
}

// wrongType checks the data type of the ETS project; mu is held.
func (m *Module) wrongType(name, dpt string) string {
	for _, link := range m.links {
		if (name == link.Switch.Address || name == link.SwitchStatus.Address) && !suits(dpt, ForSwitch) {
			return fmt.Sprintf("The data type is %s, but switching needs %s.", dpt, dptSwitch)
		}
		if (name == link.Brightness.Address || name == link.BrightnessStatus.Address) && !suits(dpt, ForBrightness) {
			return fmt.Sprintf("The data type is %s, but the brightness needs %s.", dpt, dptBrightness)
		}
		if (name == link.Contact.Address || name == link.Housing.Address) && !suits(dpt, ForSwitch) {
			return fmt.Sprintf("The data type is %s, but a contact needs %s.", dpt, dptContact)
		}
		if name == link.Dimming.Address && !suits(dpt, ForDimming) {
			return fmt.Sprintf("The data type is %s, but dimming needs %s.", dpt, dptDimming)
		}
	}
	return ""
}

func (m *Module) setConnected(connected bool, problem string) {
	m.mu.Lock()
	changed := m.status.Connected != connected || m.status.Problem != problem
	reconnected := connected && !m.status.Connected
	m.status.Connected, m.status.Problem = connected, problem
	ids := slices.Collect(maps.Keys(m.links))
	m.mu.Unlock()
	if reconnected {
		m.Logger.Info("connected to the KNX gateway", "url", m.client.URL.String(), "client", m.client.ClientID, "devices", len(ids))
		signal(m.outdated)
	}
	if changed {
		m.changed(ids...)
	}
}

// received takes a telegram from the gateway. Only telegrams from the bus
// arrive here; the gateway does not repeat values that were written through
// it, and it does not send the last value after a subscription.
func (m *Module) received(t telegram) {
	m.mu.Lock()
	for name, a := range m.addresses {
		if t.datapoint != "" && a.point.ID == t.datapoint {
			t.address = name // may have a new one that is not known here yet
			break
		}
	}
	a := m.addresses[t.address]
	if a == nil || t.stamp != "" && t.stamp == a.stamp { // unlinked, or twice while the connection is renewed
		m.mu.Unlock()
		return
	}
	now := time.Now()
	at, err := time.Parse(time.RFC3339, t.stamp)
	if last, lastErr := time.Parse(time.RFC3339, a.stamp); err == nil && lastErr == nil && suits(a.point.Meta.DPT, ForDimming) &&
		at.Before(last) && last.Sub(at) < m.timing.maxWait {
		// The start of dimming after its stop: the gateway does not guarantee
		// the order, and a second connection may repeat it.
		m.mu.Unlock()
		m.Logger.Debug("late KNX telegram ignored", "address", t.address, "value", t.value, "timestamp", t.stamp)
		return
	}
	a.stamp = t.stamp
	if err == nil && now.Sub(at) > m.timing.maxAge {
		// The gateway also reports telegrams that it imports from a log.
		m.mu.Unlock()
		m.Logger.Warn("old KNX telegram ignored; check the clocks if this happens often", "address", t.address, "timestamp", t.stamp)
		return
	}
	m.status.LastTelegram, a.at, a.value, a.problem = now, now, "", ""
	var ids []device
	for id, link := range m.links {
		var r request
		var err error
		switch t.address {
		case link.Switch.Address:
			r, a.value, err = switchRequest(t)
		case link.Brightness.Address:
			r, a.value, err = brightnessRequest(t)
		case link.Dimming.Address:
			var d dimming
			d, a.value, err = dimmingRequest(t)
			ids = append(ids, id)
			if err != nil {
				a.problem = sentence(err)
				continue
			}
			d.since = now
			m.dims[id] = d // a stop replaces a start that was not carried out yet
			if d.percent > 0 {
				delete(m.pending, id) // it would end the movement
			}
			continue
		default:
			continue
		}
		ids = append(ids, id)
		if err != nil {
			a.problem = sentence(err)
			continue
		}
		r.since = now
		if r.on && r.percent == 0 {
			// On right after a brightness: the brightness turns it on.
			r.percent = cmp.Or(m.pending[id].percent, link.OnBrightness)
		}
		m.pending[id] = r
	}
	problem, meaning, title := a.problem, a.value, a.point.Attributes.Title
	m.mu.Unlock()
	m.Logger.Debug("KNX telegram received", "address", t.address, "name", title, "dpt", t.dpt, "value", t.value,
		"meaning", meaning, "timestamp", t.stamp)
	if problem != "" {
		m.Logger.Warn("KNX telegram not understood", "address", t.address, "error", problem)
	}
	signal(m.telegrams)
	m.changed(ids...)
}

func switchRequest(t telegram) (request, string, error) {
	switch t.value {
	case "true", "1":
		return request{on: true}, "On", nil
	case "false", "0":
		return request{}, "Off", nil
	}
	return request{}, "", fmt.Errorf("the last telegram had no value for switching (data type %s)", cmp.Or(t.dpt, "unknown"))
}

func brightnessRequest(t telegram) (request, string, error) {
	percent, err := strconv.ParseFloat(t.value, 64)
	// Other types of DPT 5 have a range of 0 to 255.
	if err != nil || t.dpt != dptBrightness || percent < 0 || percent > 100 {
		return request{}, "", fmt.Errorf("the last telegram had no brightness in percent (data type %s)", cmp.Or(t.dpt, "unknown"))
	}
	value := int(percent + .5)
	return request{on: value > 0, percent: value}, fmt.Sprintf("%d %%", value), nil
}

// dimmingRequest reads a telegram with four bits: the direction and a step
// code, which is 0 for "stop" and otherwise halves the range with every number.
// The gateway either decodes them or passes them on as a number.
func dimmingRequest(t telegram) (dimming, string, error) {
	var decoded struct {
		Increase *bool `json:"increase"`
		StepCode *int  `json:"stepCode"`
	}
	up, code := false, -1
	if raw, err := strconv.Atoi(t.value); err == nil && raw >= 0 && raw <= 15 {
		up, code = raw&8 != 0, raw&7
	} else if json.Unmarshal([]byte(t.value), &decoded) == nil && decoded.Increase != nil && decoded.StepCode != nil {
		up, code = *decoded.Increase, *decoded.StepCode
	}
	switch {
	case code < 0 || code > 7 || !suits(t.dpt, ForDimming):
		return dimming{}, "", fmt.Errorf("the last telegram had no value for dimming (data type %s)", cmp.Or(t.dpt, "unknown"))
	case code == 0:
		return dimming{}, "Stop", nil
	case up:
		return dimming{up: true, percent: 100 >> (code - 1)}, "Brighter", nil
	default:
		return dimming{percent: 100 >> (code - 1)}, "Darker", nil
	}
}

// dim carries out the last telegrams for dimming. They do not wait for other
// commands of the device: the lamp has to follow the finger.
func (m *Module) dim() {
	m.mu.Lock()
	dims := maps.Clone(m.dims)
	m.mu.Unlock()
	for id, d := range dims {
		m.mu.Lock()
		if m.dims[id] == d {
			delete(m.dims, id)
		}
		m.mu.Unlock()
		if d.percent == 0 {
			m.finished(id, "stop dimming", d.since, m.commands(id).DimStop(id.id))
		} else {
			command := fmt.Sprintf("darker by up to %d %%", d.percent)
			if d.up {
				command = fmt.Sprintf("brighter by up to %d %%", d.percent)
			}
			m.finished(id, command, d.since, m.commands(id).Dim(id.id, d.up, d.percent))
		}
	}
}

// finished logs the command for a telegram and keeps why it was not carried
// out. since is the time of the telegram.
func (m *Module) finished(id device, command string, since time.Time, err error) {
	dropped := ""
	if err != nil { // never later: nobody expects the lamp to change then
		dropped = sentence(err)
		m.Logger.Warn("KNX telegram not carried out", "device", id.id, "bridge", id.bridge, "error", err.Error())
	} else {
		m.Logger.Debug("command for KNX telegram given", "device", id.id, "name", m.deviceName(id), "command", command,
			"afterMs", time.Since(since).Milliseconds(), "bridge", id.bridge)
	}
	m.mu.Lock()
	changed := m.dropped[id] != dropped
	m.dropped[id] = dropped
	m.mu.Unlock()
	if changed {
		m.changed(id)
	}
}

func (m *Module) deviceName(id device) string {
	device, _, _ := m.device(id)
	return device.Name
}

// carryOut starts the commands for the last telegrams. A device that is busy
// gets its command afterwards.
func (m *Module) carryOut() {
	m.dim()
	m.mu.Lock()
	pending := maps.Clone(m.pending)
	m.mu.Unlock()
	for id, r := range pending {
		var command string
		var err error
		switch device, _, ok := m.device(id); {
		case !ok:
			err = commands.ErrUnknownDevice
		case device.Command.Phase == state.Running:
			err = commands.ErrBusy
		case !r.on:
			command = "off"
			err = m.commands(id).Power(id.id, tasmota.PowerOff)
		case r.percent > 0:
			command = fmt.Sprintf("brightness %d %%", r.percent)
			err = m.commands(id).Dimmer(id.id, r.percent)
		default:
			command = "on"
			err = m.commands(id).Power(id.id, tasmota.PowerOn)
		}
		if errors.Is(err, commands.ErrBusy) && time.Since(r.since) < m.timing.maxWait {
			continue // the end of the running command wakes Run
		}
		m.mu.Lock()
		if m.pending[id] == r {
			delete(m.pending, id)
		}
		m.mu.Unlock()
		m.finished(id, command, r.since, err)
	}
}

// sendStatus writes the reported state of the devices to the bus whenever it
// differs from what was sent last.
func (m *Module) sendStatus(ctx context.Context) {
	delay := m.timing.retryMin
	for {
		var retry <-chan time.Time
		if m.sendChanges(ctx) {
			delay = m.timing.retryMin
		} else {
			retry = time.After(delay)
			delay = min(2*delay, m.timing.retryMax)
		}
		select {
		case <-ctx.Done():
			return
		case <-m.outdated:
			if retry != nil { // do not try faster because devices report something
				select {
				case <-ctx.Done():
					return
				case <-retry:
				}
			}
		case <-retry:
		}
	}
}

// sendChanges looks at the connection and at each device only once. Otherwise a
// change in between would send the brightness before the switch status. What
// changes meanwhile wakes sendStatus again.
func (m *Module) sendChanges(ctx context.Context) (ok bool) {
	m.mu.Lock()
	links, connected := m.links, m.status.Connected // links are replaced, never changed
	m.mu.Unlock()
	if !connected {
		return true
	}
	ok = true
	for _, id := range slices.SortedFunc(maps.Keys(links), device.compare) {
		device, _, known := m.device(id)
		if !known {
			continue
		}
		for _, address := range links[id].status() {
			if !m.sendValue(ctx, id, device, links[id], address) {
				ok = false
			}
		}
	}
	return ok
}

func (m *Module) sendValue(ctx context.Context, id device, reported state.Device, link Link, name string) (ok bool) {
	m.mu.Lock()
	dpt := "" // not known before the gateway was asked
	if a := m.addresses[name]; a != nil {
		dpt = a.point.Meta.DPT
	}
	value, shown := statusValue(reported, link, name, dpt)
	skip := value == "" || value == m.sent[name] || !m.status.Connected || m.links[id] != link
	m.mu.Unlock()
	if skip {
		return true
	}
	point, err := m.point(ctx, name)
	if err == nil && point.ID == "" {
		return true // the link has changed; resolve wakes sendStatus
	}
	if err == nil {
		value, shown = statusValue(reported, link, name, point.Meta.DPT)
		err = m.client.write(ctx, point.ID, value)
	}
	if ctx.Err() != nil {
		return true
	}
	m.mu.Lock()
	if a := m.addresses[name]; a != nil && m.links[id] == link {
		if err == nil {
			m.sent[name] = value
			m.status.LastStatus = time.Now()
			a.value, a.at, a.problem = shown, m.status.LastStatus, m.wrongType(name, point.Meta.DPT)
		} else {
			a.problem = sentence(err)
		}
	}
	m.mu.Unlock()
	if err != nil {
		m.Logger.Warn("KNX status not sent", "address", name, "error", err.Error())
	} else {
		m.Logger.Debug("KNX status sent", "address", name, "name", point.Attributes.Title, "value", shown, "device", id.id, "bridge", id.bridge)
	}
	m.changed(id)
	return err == nil
}

// point returns the datapoint of an address in the links, from the gateway if
// it is not known yet.
func (m *Module) point(ctx context.Context, name string) (datapoint, error) {
	known := func() (point datapoint, problem string) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if a := m.addresses[name]; a != nil {
			return a.point, a.problem
		}
		return datapoint{}, ""
	}
	if point, _ := known(); point.ID != "" {
		return point, nil
	}
	if err := m.resolve(ctx, false); err != nil {
		return datapoint{}, err
	}
	point, problem := known()
	if point.ID == "" && problem != "" {
		return point, errors.New(strings.TrimSuffix(problem, "."))
	}
	return point, nil
}

// statusValue is the reported value for the gateway and for people, "" if the
// device has not reported it. As usual for KNX, a lamp that is off has the
// brightness 0. dpt is the data type of the address: it decides about the value
// of a contact.
func statusValue(d state.Device, link Link, address, dpt string) (value, shown string) {
	switch {
	case address == link.SwitchStatus.Address && d.Power != nil:
		if *d.Power {
			return "1", "On"
		}
		return "0", "Off"
	case address == link.BrightnessStatus.Address && d.Power != nil && !*d.Power:
		return "0", "0 %"
	case address == link.BrightnessStatus.Address && d.Dimmer != nil:
		percent := tasmota.DimmerPercent(*d.Dimmer)
		return strconv.Itoa(percent), fmt.Sprintf("%d %%", percent)
	case address == link.Contact.Address:
		return contactValue(d.ContactOpen(), dpt)
	case address == link.Housing.Address:
		return contactValue(d.HousingOpen(), dpt)
	}
	return "", ""
}

// contactValue returns 1 for an open contact, as in DPT 1.019 (window/door) and
// 1.005 (alarm). Only DPT 1.009 (open/close) defines 0 as open.
func contactValue(open *bool, dpt string) (value, shown string) {
	if open == nil {
		return "", ""
	}
	number, sub, _ := parseType(dpt)
	value, shown = "0", "Closed"
	if *open != (number == 1 && sub == 9) {
		value = "1"
	}
	if *open {
		shown = "Open"
	}
	return value, fmt.Sprintf("%s (%s)", shown, value)
}

func sentence(err error) string {
	text := err.Error()
	return strings.ToUpper(text[:1]) + text[1:] + "."
}
