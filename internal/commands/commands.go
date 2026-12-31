// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package commands is the only way to send commands to the bridge. It also
// follows the bridge: it applies the received messages to the state and reads
// the devices again whenever the bridge comes online.
package commands

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// Publisher sends a command now or fails; it must not send it later.
type Publisher func(ctx context.Context, topic, payload string) error

// Timeouts of the commands. Zero values are replaced by the defaults.
type Timeouts struct {
	Query time.Duration // answered by the bridge itself, default 3s
	Send  time.Duration // answered by the device, default 7s
	Probe time.Duration // answered by every endpoint of the device, default 20s
	Join  time.Duration // opening and closing the network, default 5s
	// Readback is the pause before the value is read, if the bridge does not
	// do that by itself, default 1s.
	Readback time.Duration
	// Leave is the time the bridge has to send a device out of the network
	// before it forgets it, default 1s.
	Leave time.Duration
	// Window is how long the bridge accepts new devices, default 60s.
	Window time.Duration
	Retry  time.Duration // pause before the devices are read again, default 10s
}

// askAgainAfter limits how often the bridge is asked for a device whose IEEE
// address it does not report.
const askAgainAfter = time.Minute

// Errors of the actions.
var (
	// ErrInvalid is wrapped by errors that explain what is wrong with a value.
	ErrInvalid       = errors.New("invalid value")
	ErrUnknownDevice = errors.New("unknown device")
	ErrUnknownGroup  = errors.New("unknown group")
	ErrIncomplete    = errors.New("the IEEE address of the device is not known yet")
	ErrUnavailable   = errors.New("the bridge is not available")
	ErrBusy          = errors.New("a command for this device is still running")
)

// Files store what the bridge does not keep. They are called after changes.
type Files struct {
	Clusters func(state.ClusterTable) error
	Groups   func(state.GroupTable) error
}

// Service controls one bridge.
type Service struct {
	topics   tasmota.Topics
	store    *state.Store
	timeouts Timeouts
	logger   *slog.Logger
	queue    *queue
	wake     chan struct{}
	files    Files
	// These say that the content of a file has changed.
	unsavedClusters, unsavedGroups chan struct{}

	mu     sync.Mutex
	reload bool // read options, device list and all devices
	// noReadback is true if the bridge does not ask devices for new values.
	noReadback bool
	// wanted are the short addresses of devices to ask for, asked when that
	// was done last.
	wanted map[string]bool
	asked  map[string]time.Time
	// reading is true until a requested reload is complete.
	reading bool
	// dimmed are the devices whose brightness has to be read after dimming.
	dimmed map[string]*time.Timer
	heard  time.Time // last message that was not retained
}

// Stats describe the work of the service.
type Stats struct {
	// LastMessage is when the bridge sent something last, LastAnswer when a
	// command succeeded last; zero if never.
	LastMessage, LastAnswer time.Time
	Running                 string // name of the running command, or ""
	Waiting                 int
	Succeeded, Failed       int // since the start
	LastFailure             Failure
	// Reading says that options and devices are being read again.
	Reading bool
}

// Failure is a command that was sent without success.
type Failure struct {
	Command, Error string
	At             time.Time
}

// Stats returns the current numbers.
func (s *Service) Stats() Stats {
	stats := s.queue.stats()
	s.mu.Lock()
	defer s.mu.Unlock()
	stats.LastMessage, stats.Reading = s.heard, s.reading
	return stats
}

// New returns the service of one bridge; call Run to start it.
func New(topics tasmota.Topics, store *state.Store, publish Publisher, files Files, timeouts Timeouts, logger *slog.Logger) *Service {
	logger = logger.With("bridge", topics.Name())
	for _, t := range []struct {
		value    *time.Duration
		fallback time.Duration
	}{
		{&timeouts.Query, 3 * time.Second},
		{&timeouts.Send, 7 * time.Second},
		{&timeouts.Probe, 20 * time.Second},
		{&timeouts.Join, 5 * time.Second},
		{&timeouts.Readback, time.Second},
		{&timeouts.Leave, time.Second},
		{&timeouts.Window, tasmota.PermitJoinDuration},
		{&timeouts.Retry, 10 * time.Second},
	} {
		if *t.value <= 0 {
			*t.value = t.fallback
		}
	}
	return &Service{
		topics: topics, store: store, timeouts: timeouts, logger: logger,
		queue: newQueue(topics, publish, timeouts.Readback, logger), wake: make(chan struct{}, 1),
		files: files, unsavedClusters: make(chan struct{}, 1), unsavedGroups: make(chan struct{}, 1),
		wanted: map[string]bool{}, asked: map[string]time.Time{}, dimmed: map[string]*time.Timer{},
	}
}

// ConnectionChanged is called when the broker connection changes. problem is
// why it is down, or why the subscription failed.
func (s *Service) ConnectionChanged(connected bool, problem string) {
	if !connected {
		s.queue.interrupt()
	}
	s.store.UpdateBridge(func(b *state.Bridge) {
		b.BrokerConnected, b.BrokerError = connected, problem
		if !connected {
			// The broker sends the last will again after the next subscription.
			b.Presence, b.Ready, b.Problem = state.PresenceUnknown, false, ""
		}
	})
}

// HandleMessage processes one received message; it does not block.
func (s *Service) HandleMessage(topic string, payload []byte, retained bool) {
	message, err := s.topics.Parse(topic, payload)
	if err != nil {
		// The payload is never logged: it can contain the network key.
		s.logger.Warn("message ignored", "topic", topic, "error", err.Error())
		return
	}
	if !retained {
		s.mu.Lock()
		s.heard = time.Now()
		s.mu.Unlock()
	}
	switch message.LWT {
	case "Online":
		s.queue.interrupt() // the bridge may have restarted
		if !retained {
			s.pairingClosed() // a restart closes the network
		}
		s.store.UpdateBridge(func(b *state.Bridge) { b.Presence, b.Ready, b.Problem = state.Online, false, "" })
		s.requestReload()
		return
	case "Offline":
		s.queue.interrupt()
		s.pairingClosed()
		s.store.UpdateBridge(func(b *state.Bridge) { b.Presence, b.Ready, b.Problem = state.Offline, false, "" })
		return
	}
	if retained {
		return // an old message says nothing about the current state
	}

	// Also without a query: the bridge reports a change of its name.
	if name, ok := message.Results[tasmota.DeviceName().Name]; ok {
		s.store.UpdateBridge(func(b *state.Bridge) { b.DeviceName = strings.TrimSpace(name) })
	}
	if message.Network != nil {
		s.store.UpdateBridge(func(b *state.Bridge) { b.Network = *message.Network })
	}
	if message.DeviceList != nil {
		s.store.SetDeviceList(message.DeviceList)
	}
	for _, report := range message.Info {
		s.store.Report(report)
	}
	for _, report := range message.Lights {
		s.store.Report(report)
	}
	for _, report := range message.Received {
		reachable := true
		report.Reachable = &reachable
		if !s.store.Report(report) {
			s.want(report.ShortAddress, false)
		}
	}
	if message.Announced != nil {
		s.store.Report(*message.Announced)
		s.want(message.Announced.ShortAddress, true)
		if id := message.Announced.IEEEAddress; s.store.Bridge().Pairing.Open {
			s.store.UpdatePairing(func(p *state.Pairing) {
				if !slices.Contains(p.Found, id) {
					p.Found = append(p.Found, id)
				}
			})
		}
	}
	if message.Clusters != nil {
		if s.store.SetClusters(*message.Clusters) {
			signal(s.unsavedClusters)
		} else {
			s.want(message.Clusters.ShortAddress, false)
		}
	}
	for _, answer := range message.GroupAnswers {
		if s.store.ApplyGroupAnswer(answer) {
			signal(s.unsavedGroups)
		}
	}
	for _, answer := range message.Reporting {
		if len(answer.Known) > 0 {
			s.store.SetReporting(answer.ShortAddress, answer.Known)
		}
	}
	if message.Coordinator != "" {
		s.store.UpdateBridge(func(b *state.Bridge) { b.IEEEAddress = message.Coordinator })
	}
	if message.Renamed != nil {
		s.store.Rename(*message.Renamed)
	}
	if message.PermitJoin != nil {
		if *message.PermitJoin {
			s.pairingOpened()
		} else {
			s.pairingClosed()
		}
	}
	// Last, so that a finished command and the new value appear together.
	s.queue.handle(message)
}

func (s *Service) pairingOpened() {
	until := time.Now().Add(s.timeouts.Window)
	s.store.UpdatePairing(func(p *state.Pairing) { p.Open, p.Until, p.Found = true, until, nil })
	// The bridge reports the end, but the message can get lost.
	time.AfterFunc(s.timeouts.Window, func() {
		if pairing := s.store.Bridge().Pairing; pairing.Open && pairing.Until.Equal(until) {
			s.pairingClosed()
		}
	})
}

func (s *Service) pairingClosed() {
	if s.store.Bridge().Pairing.Open {
		s.store.UpdatePairing(func(p *state.Pairing) { p.Open, p.Until = false, time.Time{} })
	}
}

func (s *Service) requestReload() {
	s.mu.Lock()
	s.reload, s.reading = true, true
	s.mu.Unlock()
	signal(s.wake)
}

// want asks the bridge for a device in the background.
func (s *Service) want(short string, always bool) {
	s.mu.Lock()
	if always || time.Since(s.asked[short]) > askAgainAfter {
		s.wanted[short] = true
		s.asked[short] = time.Now()
	}
	s.mu.Unlock()
	signal(s.wake)
}

func signal(wake chan<- struct{}) {
	select {
	case wake <- struct{}{}:
	default:
	}
}

// Run sends the commands and reads the devices until ctx ends.
func (s *Service) Run(ctx context.Context) {
	var background sync.WaitGroup
	defer background.Wait()
	background.Go(func() { s.queue.run(ctx) })
	background.Go(func() {
		s.saveChanges(ctx, "clusters", s.unsavedClusters, func() error { return s.files.Clusters(s.store.Clusters()) })
	})
	background.Go(func() {
		s.saveChanges(ctx, "groups", s.unsavedGroups, func() error { return s.files.Groups(s.store.Groups()) })
	})

	for {
		var retry <-chan time.Time
		if err := s.readDevices(ctx); err != nil && ctx.Err() == nil {
			retry = time.After(s.timeouts.Retry)
		} else {
			s.mu.Lock()
			s.reading = s.reload // requested again meanwhile
			s.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-retry:
		}
	}
}

// saveChanges writes a file after every change until ctx ends.
func (s *Service) saveChanges(ctx context.Context, what string, unsaved <-chan struct{}, save func() error) {
	for last := false; !last; {
		select {
		case <-unsaved:
		case <-ctx.Done():
			select { // a change right before the end
			case <-unsaved:
				last = true
			default:
				return
			}
		}
		if err := save(); err != nil {
			s.logger.Error("the "+what+" could not be saved", "error", err.Error())
		}
	}
}

// readDevices does the outstanding queries. An error means the device list
// could not be read; it is tried again.
func (s *Service) readDevices(ctx context.Context) error {
	if bridge := s.store.Bridge(); !bridge.BrokerConnected || bridge.Presence != state.Online {
		return nil // the next "Online" starts over
	}
	s.mu.Lock()
	reload := s.reload
	s.reload = false
	s.mu.Unlock()

	if reload {
		if err := s.readBridge(ctx); err != nil {
			s.mu.Lock()
			s.reload = true
			s.mu.Unlock()
			if !errors.Is(err, ErrInterrupted) && ctx.Err() == nil {
				s.store.UpdateBridge(func(b *state.Bridge) { b.Problem = bridgeProblem(err) })
			}
			return err
		}
	}

	s.mu.Lock()
	wanted := s.wanted
	s.wanted = map[string]bool{}
	s.mu.Unlock()
	for short := range wanted {
		// Not fatal: the device stays in the list without details.
		_ = s.do(ctx, tasmota.DeviceInfo(short), matchInfo(short))
	}
	s.readMissing(ctx, wanted)
	return nil
}

// readBridge checks the options that change the message format and reads the
// name and address of the bridge and the device list; then the bridge is ready.
func (s *Service) readBridge(ctx context.Context) error {
	var unsupported []string
	for _, option := range tasmota.FormatOptions() {
		err := s.do(ctx, option, func(m tasmota.Message) (bool, error) {
			answer, ok := m.Results[option.Name]
			if ok && tasmota.OptionOn(answer) {
				unsupported = append(unsupported, option.Name)
			}
			return ok || m.UnknownCommand(), nil
		})
		if err != nil {
			return err
		}
	}
	if len(unsupported) > 0 {
		s.logger.Warn("unsupported Tasmota options are on", "options", unsupported)
	}
	s.store.UpdateBridge(func(b *state.Bridge) { b.Options = unsupported })

	option := tasmota.NoReadback()
	err := s.do(ctx, option, func(m tasmota.Message) (bool, error) {
		answer, ok := m.Results[option.Name]
		if ok {
			s.mu.Lock()
			s.noReadback = tasmota.OptionOn(answer)
			s.mu.Unlock()
		}
		return ok || m.UnknownCommand(), nil
	})
	if err != nil {
		return err
	}

	name := tasmota.DeviceName()
	err = s.do(ctx, name, func(m tasmota.Message) (bool, error) {
		_, ok := m.Results[name.Name] // stored by HandleMessage
		return ok || m.UnknownCommand(), nil
	})
	if err != nil {
		return err
	}

	err = s.do(ctx, tasmota.NetworkStatus(), func(m tasmota.Message) (bool, error) {
		return m.Network != nil || m.UnknownCommand(), nil // stored by HandleMessage
	})
	if err != nil && !errors.Is(err, ErrTimeout) { // only shown, so the devices work without it
		return err
	}

	err = s.do(ctx, tasmota.ListDevices(), func(m tasmota.Message) (bool, error) {
		return m.DeviceList != nil, rejected(m, "ZbStatus1")
	})
	if err != nil {
		return err
	}
	devices := s.store.Snapshot().Devices
	s.mu.Lock()
	for _, device := range devices {
		s.wanted[device.ShortAddress] = true
	}
	s.mu.Unlock()
	s.logger.Info("bridge ready", "devices", len(devices))
	s.store.UpdateBridge(func(b *state.Bridge) { b.Ready, b.Problem = b.Presence == state.Online, "" })
	return nil
}

func matchInfo(short string) matcher {
	return func(m tasmota.Message) (bool, error) {
		for _, report := range m.Info {
			if report.ShortAddress == short {
				return true, nil
			}
		}
		return false, rejected(m, "ZbInfo")
	}
}

// rejected is the error of a command that was answered with a text other than
// "Done", e.g. {"ZbSend":"Unknown device"}.
func rejected(m tasmota.Message, command string) error {
	if answer, ok := m.Results[command]; ok && answer != "Done" {
		return fmt.Errorf("the bridge answered %q", answer)
	}
	if m.UnknownCommand() {
		return fmt.Errorf("the bridge does not know the command %s", command)
	}
	return nil
}

// refused is the error of a command that the device itself has declined.
func refused(m tasmota.Message, short string, cluster int) error {
	if r := m.Response; r != nil && r.ShortAddress == short && r.Refused(cluster) {
		return fmt.Errorf("the device refused the command: %s", cmp.Or(r.Text, fmt.Sprintf("status 0x%02X", r.Status)))
	}
	return nil
}

func bridgeProblem(err error) string {
	if errors.Is(err, ErrTimeout) {
		return "The bridge does not answer to commands. Check that the MQTT user may publish to its command topic."
	}
	return "The device list could not be read: " + err.Error() + "."
}

// do runs a query and waits for its result.
func (s *Service) do(ctx context.Context, command tasmota.Command, match matcher) error {
	result, err := s.queue.add(&job{
		prepare:    func() (request, error) { return request{command: command, match: match}, nil },
		timeout:    s.timeouts.Query,
		background: true,
	})
	if err != nil {
		return err
	}
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func deviceProblem(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrTimeout):
		return "No answer from the device."
	}
	return sentence(err)
}

// problemOf is the deviceProblem of a known device. A battery device that does
// not answer is most likely not broken, so the text says how to reach it.
func (s *Service) problemOf(id string, err error) string {
	if errors.Is(err, ErrTimeout) {
		if device, _, ok := s.store.Device(id); ok && device.Sleeps() {
			return "No answer: the device is probably asleep. Press its button briefly, then try again right away."
		}
	}
	return deviceProblem(err)
}

// sentence turns an error into a text for the page.
func sentence(err error) string {
	text := err.Error()
	return strings.ToUpper(text[:1]) + text[1:] + "."
}
