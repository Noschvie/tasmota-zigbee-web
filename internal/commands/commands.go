// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package commands is the only way to send commands to the bridge. It also
// follows the bridge: it applies the received messages to the state and reads
// the devices again whenever the bridge comes online.
package commands

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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
	Retry time.Duration // pause before the devices are read again, default 10s
}

// askAgainAfter limits how often the bridge is asked for a device whose IEEE
// address it does not report.
const askAgainAfter = time.Minute

// Errors of Power.
var (
	ErrUnknownDevice = errors.New("unknown device")
	ErrIncomplete    = errors.New("the IEEE address of the device is not known yet")
	ErrUnavailable   = errors.New("the bridge is not available")
	ErrBusy          = errors.New("a command for this device is still running")
)

// Service controls one bridge.
type Service struct {
	topics   tasmota.Topics
	store    *state.Store
	timeouts Timeouts
	logger   *slog.Logger
	queue    *queue
	wake     chan struct{}

	mu     sync.Mutex
	reload bool // read options, device list and all devices
	// wanted are the short addresses of devices to ask for, asked when that
	// was done last.
	wanted map[string]bool
	asked  map[string]time.Time
}

// New returns the service of one bridge; call Run to start it.
func New(topics tasmota.Topics, store *state.Store, publish Publisher, timeouts Timeouts, logger *slog.Logger) *Service {
	for _, t := range []struct {
		value    *time.Duration
		fallback time.Duration
	}{
		{&timeouts.Query, 3 * time.Second},
		{&timeouts.Send, 7 * time.Second},
		{&timeouts.Retry, 10 * time.Second},
	} {
		if *t.value <= 0 {
			*t.value = t.fallback
		}
	}
	return &Service{
		topics: topics, store: store, timeouts: timeouts, logger: logger,
		queue: newQueue(topics, publish, logger), wake: make(chan struct{}, 1),
		wanted: map[string]bool{}, asked: map[string]time.Time{},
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
	switch message.LWT {
	case "Online":
		s.queue.interrupt() // the bridge may have restarted
		s.store.UpdateBridge(func(b *state.Bridge) { b.Presence, b.Ready, b.Problem = state.Online, false, "" })
		s.requestReload()
		return
	case "Offline":
		s.queue.interrupt()
		s.store.UpdateBridge(func(b *state.Bridge) { b.Presence, b.Ready, b.Problem = state.Offline, false, "" })
		return
	}
	if retained {
		return // an old message says nothing about the current state
	}

	if message.DeviceList != nil {
		s.store.SetDeviceList(message.DeviceList)
	}
	for _, report := range message.Info {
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
	}
	// Last, so that a finished command and the new value appear together.
	s.queue.handle(message)
}

func (s *Service) requestReload() {
	s.mu.Lock()
	s.reload = true
	s.mu.Unlock()
	s.signal()
}

// want asks the bridge for a device in the background.
func (s *Service) want(short string, always bool) {
	s.mu.Lock()
	if always || time.Since(s.asked[short]) > askAgainAfter {
		s.wanted[short] = true
		s.asked[short] = time.Now()
	}
	s.mu.Unlock()
	s.signal()
}

func (s *Service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run sends the commands and reads the devices until ctx ends.
func (s *Service) Run(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.queue.run(ctx)
	}()
	defer func() { <-done }()

	for {
		var retry <-chan time.Time
		if err := s.readDevices(ctx); err != nil && ctx.Err() == nil {
			retry = time.After(s.timeouts.Retry)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-retry:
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
		_ = s.do(ctx, tasmota.DeviceInfo(short), func(m tasmota.Message) (bool, error) {
			for _, report := range m.Info {
				if report.ShortAddress == short {
					return true, nil
				}
			}
			return false, rejected(m, "ZbInfo")
		})
	}
	return nil
}

// readBridge checks the options that change the message format and reads the
// device list; then the bridge is ready.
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
		s.logger.Warn("unsupported Tasmota options are on", "bridge", s.topics.Name(), "options", unsupported)
	}
	s.store.UpdateBridge(func(b *state.Bridge) { b.Options = unsupported })

	err := s.do(ctx, tasmota.ListDevices(), func(m tasmota.Message) (bool, error) {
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
	s.logger.Info("bridge ready", "bridge", s.topics.Name(), "devices", len(devices))
	s.store.UpdateBridge(func(b *state.Bridge) { b.Ready, b.Problem = b.Presence == state.Online, "" })
	return nil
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

func bridgeProblem(err error) string {
	if errors.Is(err, ErrTimeout) {
		return "The bridge does not answer to commands. Check that the MQTT user may publish to its command topic."
	}
	return "The device list could not be read: " + err.Error() + "."
}

// do runs a query and waits for its result.
func (s *Service) do(ctx context.Context, command tasmota.Command, match matcher) error {
	result, err := s.queue.add(&job{
		prepare: func() (tasmota.Command, matcher, error) { return command, match, nil },
		timeout: s.timeouts.Query,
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

// Power switches a device. It returns once the command is queued; the state
// of the device shows the progress and the result.
func (s *Service) Power(id string, power tasmota.Power) error {
	device, bridge, ok := s.store.Device(id)
	switch {
	case !ok:
		return ErrUnknownDevice
	case !device.Complete():
		return ErrIncomplete
	case !bridge.Controllable():
		return ErrUnavailable
	case !s.store.BeginCommand(id):
		return ErrBusy
	}

	result, err := s.queue.add(&job{timeout: s.timeouts.Send, prepare: func() (tasmota.Command, matcher, error) {
		device, _, ok := s.store.Device(id)
		if !ok {
			return tasmota.Command{}, nil, ErrUnknownDevice
		}
		short := device.ShortAddress
		return tasmota.SendPower(short, power), func(m tasmota.Message) (bool, error) {
			// "Done" only means that the bridge has accepted the command; the
			// value reported by the device decides.
			for _, report := range m.Received {
				if report.ShortAddress == short && report.Power != nil &&
					(power == tasmota.PowerToggle || *report.Power == (power == tasmota.PowerOn)) {
					return true, nil
				}
			}
			return false, rejected(m, "ZbSend")
		}, nil
	}})
	if err != nil {
		s.store.EndCommand(id, sentence(err))
		return err
	}
	go func() { s.store.EndCommand(id, deviceProblem(<-result)) }()
	return nil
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

// sentence turns an error into a text for the page.
func sentence(err error) string {
	text := err.Error()
	return strings.ToUpper(text[:1]) + text[1:] + "."
}
