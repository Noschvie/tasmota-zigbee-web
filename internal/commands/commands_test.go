// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package commands

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/config"
	"github.com/noschvie/tasmota-zigbee-web/internal/mqtt"
	"github.com/noschvie/tasmota-zigbee-web/internal/simbridge"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

const (
	lamp  = "0x000D6F00AABBCCDD"
	quiet = "0x000D6F0000000002"
)

type fixture struct {
	*Service
	store  *state.Store
	bridge *simbridge.Bridge
	saved  *atomic.Pointer[state.ClusterTable]
	groups *atomic.Pointer[state.GroupTable]
}

// start connects a service to a simulated bridge over a real MQTT connection.
func start(t *testing.T) fixture {
	t.Helper()
	return startWith(t, nil, nil)
}

// startWith does the same with the clusters of an earlier run and a change to
// the bridge before the service connects.
func startWith(t *testing.T, known state.ClusterTable, prepare func(*simbridge.Bridge, *Timeouts)) fixture {
	t.Helper()
	off, level, ct := 0, 120, 250
	bridge, err := simbridge.Start("127.0.0.1:0", "bridge", "", "",
		simbridge.Device{Short: "0xE1A7", IEEE: lamp, Name: "Lamp", Model: "DALI", Power: &off, Dimmer: &level, CT: &ct, LinkQuality: 80,
			Endpoints: []simbridge.Endpoint{{ID: 15, Input: []string{"0x0006", "0x0008"}, Output: []string{"0x0019"}}, {ID: 242}}},
		simbridge.Device{Short: "0x0002", IEEE: quiet, Name: "Quiet", Silent: true})
	if err != nil {
		t.Fatal(err)
	}
	timeouts := Timeouts{Query: 2 * time.Second, Send: 300 * time.Millisecond, Probe: 300 * time.Millisecond, Join: 300 * time.Millisecond,
		Readback: 20 * time.Millisecond, Window: 400 * time.Millisecond, Retry: 50 * time.Millisecond}
	if prepare != nil {
		prepare(bridge, &timeouts)
	}
	topics, err := tasmota.NewTopics("bridge", tasmota.DefaultFullTopic, tasmota.DefaultPrefixes)
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.DiscardHandler)
	saved, groups := new(atomic.Pointer[state.ClusterTable]), new(atomic.Pointer[state.GroupTable])
	store := state.New("bridge", known, nil, nil)
	var service *Service
	client := mqtt.New(config.MQTTConfig{Broker: &url.URL{Scheme: "mqtt", Host: bridge.Address()}, ClientID: "test"}, logger,
		func(s mqtt.State) {
			service.ConnectionChanged(s.Phase == mqtt.Connected, s.Problem(topics.Subscriptions()))
		})
	service = New(topics, store, client.Publish, Files{
		Clusters: func(table state.ClusterTable) error { saved.Store(&table); return nil },
		Groups:   func(table state.GroupTable) error { groups.Store(&table); return nil }},
		timeouts, logger)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{}, 2)
	go func() { service.Run(ctx); done <- struct{}{} }()
	go func() { _ = client.Run(ctx, topics.Subscriptions(), service.HandleMessage); done <- struct{}{} }()
	t.Cleanup(func() { cancel(); <-done; <-done })

	f := fixture{service, store, bridge, saved, groups}
	f.eventually(t, "devices with details", func() bool {
		d, b, _ := store.Device(lamp)
		q, _, _ := store.Device(quiet)
		return b.Controllable() && d.Complete() && q.Complete()
	})
	return f
}

func (f fixture) eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s; state %+v; commands %v", what, f.store.Snapshot(), f.bridge.Commands())
		}
	}
}

func (f fixture) device(id string) state.Device {
	device, _, _ := f.store.Device(id)
	return device
}

func (f fixture) sent(prefix string) int {
	n := 0
	for _, command := range f.bridge.Commands() {
		if strings.HasPrefix(command, prefix) {
			n++
		}
	}
	return n
}

func TestSwitching(t *testing.T) {
	f := start(t)
	for _, step := range []struct {
		power tasmota.Power
		want  bool
	}{{tasmota.PowerOn, true}, {tasmota.PowerOff, false}, {tasmota.PowerToggle, true}} {
		if err := f.Power(lamp, step.power); err != nil {
			t.Fatal(err)
		}
		f.eventually(t, string(step.power), func() bool {
			d := f.device(lamp)
			return d.Command.Phase == state.Idle && *d.Power == step.want
		})
	}
	if !slices.Contains(f.bridge.Commands(), `ZbSend {"Device":"0xE1A7","Send":{"Power":"on"}}`) {
		t.Errorf("commands = %v", f.bridge.Commands())
	}
}

func TestDeviceName(t *testing.T) {
	f := startWith(t, nil, func(bridge *simbridge.Bridge, _ *Timeouts) { bridge.SetOption("DeviceName", "Hallway") })
	if name := f.store.Bridge().DeviceName; name != "Hallway" {
		t.Errorf("device name = %q", name)
	}
	f.bridge.Publish("stat", "RESULT", `{"DeviceName":"Attic"}`, false) // changed in Tasmota
	f.eventually(t, "new name", func() bool { return f.store.Bridge().DeviceName == "Attic" })
}

func TestNetwork(t *testing.T) {
	f := start(t)
	want := tasmota.Network{Hostname: "tasmota-sim-1234", IPAddress: "192.0.2.10", WebServer: true}
	if got := f.store.Bridge().Network; got != want {
		t.Errorf("network = %+v", got)
	}
}

func TestChangeAtTheDevice(t *testing.T) {
	f := start(t)
	f.bridge.Switch("0xE1A7", 1)
	f.eventually(t, "reported change", func() bool { return *f.device(lamp).Power })
}

// "Done" alone is no success: the device has to report the value.
func TestNoAnswerFromDevice(t *testing.T) {
	f := start(t)
	if err := f.Power(quiet, tasmota.PowerOn); err != nil {
		t.Fatal(err)
	}
	if err := f.Power(quiet, tasmota.PowerOn); !errors.Is(err, ErrBusy) {
		t.Errorf("second command = %v", err)
	}
	f.eventually(t, "failure", func() bool { return f.device(quiet).Command.Phase == state.Failed })
	if d := f.device(quiet); d.Power != nil || !strings.HasPrefix(d.Command.Error, "No answer") {
		t.Errorf("device = %+v", d)
	}
}

// Offline ends running commands, refuses new ones, and nothing is sent later.
func TestOffline(t *testing.T) {
	f := start(t)
	if err := f.Power(quiet, tasmota.PowerOn); err != nil {
		t.Fatal(err)
	}
	if err := f.Power(lamp, tasmota.PowerOn); err != nil { // waits behind the first
		t.Fatal(err)
	}
	f.eventually(t, "first command", func() bool { return f.sent("ZbSend") == 1 })
	f.bridge.SetOnline(false)
	f.eventually(t, "both failed", func() bool {
		return f.device(quiet).Command.Phase == state.Failed && f.device(lamp).Command.Phase == state.Failed
	})
	if err := f.Power(lamp, tasmota.PowerOn); !errors.Is(err, ErrUnavailable) {
		t.Errorf("command while offline = %v", err)
	}
	lists := f.sent("ZbStatus1")
	f.bridge.SetOnline(true)
	f.eventually(t, "ready again", func() bool { return f.store.Bridge().Controllable() && f.sent("ZbStatus1") > lists })
	if n := f.sent("ZbSend"); n != 1 {
		t.Errorf("%d switching commands sent, want 1", n)
	}
}

func TestBridgeWithoutAnswerAndWithOptions(t *testing.T) {
	f := startWith(t, nil, func(_ *simbridge.Bridge, timeouts *Timeouts) { timeouts.Query = 200 * time.Millisecond })
	f.bridge.SetMute(true)
	f.bridge.SetOption("SetOption83", "ON")
	f.bridge.SetOnline(true)
	f.eventually(t, "problem", func() bool { return strings.Contains(f.store.Bridge().Problem, "does not answer") })
	f.bridge.SetMute(false)
	f.eventually(t, "recovery", func() bool { return f.store.Bridge().Controllable() })
	if got := f.store.Bridge().Options; !slices.Equal(got, []string{"SetOption83"}) {
		t.Errorf("options = %v", got)
	}
}

func TestInvalidTargets(t *testing.T) {
	f := start(t)
	if err := f.Power("0x0000000000000001", tasmota.PowerOn); !errors.Is(err, ErrUnknownDevice) {
		t.Errorf("unknown device = %v", err)
	}
	f.HandleMessage("tele/bridge/SENSOR", []byte(`{"ZbReceived":{"0x0009":{"Device":"0x0009","Power":1}}}`), false)
	if err := f.Power("0x0009", tasmota.PowerOn); !errors.Is(err, ErrIncomplete) {
		t.Errorf("incomplete device = %v", err)
	}
	f.eventually(t, "question about the new device", func() bool { return f.sent("ZbInfo 0x0009") == 1 })
}

func TestRetainedStateIsIgnored(t *testing.T) {
	f := start(t)
	f.HandleMessage("tele/bridge/SENSOR", []byte(`{"ZbReceived":{"0xE1A7":{"Device":"0xE1A7","Power":1}}}`), true)
	if *f.device(lamp).Power {
		t.Error("retained message changed the state")
	}
}

// Commands never overlap, because answers do not say what they belong to.
func TestOneCommandAtATime(t *testing.T) {
	topics, _ := tasmota.NewTopics("bridge", tasmota.DefaultFullTopic, tasmota.DefaultPrefixes)
	var running, overlaps atomic.Int32
	var q *queue
	q = newQueue(topics, func(context.Context, string, string) error {
		if running.Add(1) > 1 {
			overlaps.Add(1)
		}
		go func() {
			time.Sleep(5 * time.Millisecond)
			running.Add(-1)
			q.handle(tasmota.Message{})
		}()
		return nil
	}, time.Second, slog.New(slog.DiscardHandler))
	go q.run(t.Context())
	var results []<-chan error
	for range 5 {
		result, err := q.add(&job{timeout: time.Second, prepare: func() (request, error) {
			return request{command: tasmota.ListDevices(), match: func(tasmota.Message) (bool, error) { return true, nil }}, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		results = append(results, result)
	}
	for _, result := range results {
		if err := <-result; err != nil {
			t.Error(err)
		}
	}
	if overlaps.Load() != 0 {
		t.Error("commands overlap")
	}
}

// The brightness also switches a lamp, but not every lamp says so.
func TestDimmerReadsPower(t *testing.T) {
	f := startWith(t, nil, func(b *simbridge.Bridge, _ *Timeouts) {
		off, level := 0, 120
		b.Join(simbridge.Device{Short: "0x0003", IEEE: "0x0000000000000003", Name: "Separate", Power: &off, Dimmer: &level, Separate: true,
			Groups:    map[int]map[int]simbridge.Scene{7: {}},
			Endpoints: []simbridge.Endpoint{{ID: 1, Input: []string{"0x0004", "0x0006", "0x0008"}, Output: []string{}}}})
	})
	const id = "0x0000000000000003"
	f.eventually(t, "device", func() bool { return f.device(id).Complete() && f.device(id).Power != nil })
	for _, step := range []struct {
		percent int
		on      bool
	}{{50, true}, {0, false}} {
		if err := f.Dimmer(id, step.percent); err != nil {
			t.Fatal(err)
		}
		f.eventually(t, "power", func() bool { d := f.device(id); return d.Command.Phase == state.Idle && *d.Power == step.on })
	}
	if n := f.sent(`ZbSend {"Device":"0x0003","Read":{"Power":true}}`); n != 2 {
		t.Errorf("%d reads; commands %v", n, f.bridge.Commands())
	}
}
