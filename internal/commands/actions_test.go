// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package commands

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/simbridge"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// run starts an action and waits for its result.
func (f fixture) run(t *testing.T, id string, err error) state.CommandStatus {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	f.eventually(t, "result", func() bool { return f.device(id).Command.Phase != state.Running })
	return f.device(id).Command
}

func TestDimmerAndColorTemperature(t *testing.T) {
	f := start(t)
	if got := f.run(t, lamp, f.Dimmer(lamp, 50)); got != (state.CommandStatus{Kind: state.Dimmer}) || *f.device(lamp).Dimmer != 127 {
		t.Errorf("dimmer: %+v, value %d", got, *f.device(lamp).Dimmer)
	}
	if got := f.run(t, lamp, f.ColorTemperature(lamp, 300)); got != (state.CommandStatus{Kind: state.CT}) || *f.device(lamp).CT != 300 {
		t.Errorf("color temperature: %+v, value %d", got, *f.device(lamp).CT)
	}
	// The device limits the value: the page shows what it reports, and why.
	got := f.run(t, lamp, f.ColorTemperature(lamp, 700))
	if got.Phase != state.Failed || got.Error != "The device reports 500 mired instead of 700." || *f.device(lamp).CT != 500 {
		t.Errorf("limited: %+v", got)
	}
	for _, want := range []string{`ZbSend {"Device":"0xE1A7","Send":{"Dimmer":127}}`, `ZbSend {"Device":"0xE1A7","Send":{"CT":300}}`} {
		if !slices.Contains(f.bridge.Commands(), want) {
			t.Errorf("%s not sent: %v", want, f.bridge.Commands())
		}
	}
}

func TestInvalidValuesAreNotSent(t *testing.T) {
	f := start(t)
	before := f.sent("ZbSend")
	for name, err := range map[string]error{
		"dimmer":  f.Dimmer(lamp, 101),
		"ct":      f.ColorTemperature(lamp, 0),
		"no name": f.Rename(lamp, " "),
		"comma":   f.Rename(lamp, "a,b"),
	} {
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if d := f.device(lamp); d.Command.Kind != "" || f.sent("ZbSend") != before {
		t.Errorf("device %+v, commands %v", d, f.bridge.Commands())
	}
}

// With SetOption116 the bridge does not ask the device, so the service does.
func TestReadback(t *testing.T) {
	f := startWith(t, nil, func(b *simbridge.Bridge, _ *Timeouts) { b.SetOption("SetOption116", "ON") })
	if got := f.run(t, lamp, f.Power(lamp, tasmota.PowerOn)); got.Phase != state.Idle || !*f.device(lamp).Power {
		t.Errorf("power: %+v", got)
	}
	if n := f.sent(`ZbSend {"Device":"0xE1A7","Read":{"Power":true}}`); n != 1 {
		t.Errorf("%d reads", n)
	}
	if options := f.store.Bridge().Options; len(options) != 0 {
		t.Errorf("SetOption116 is supported, but reported: %v", options)
	}
}

func TestRename(t *testing.T) {
	f := start(t)
	if got := f.run(t, lamp, f.Rename(lamp, "Küche")); got.Phase != state.Idle || f.device(lamp).Name != "Küche" {
		t.Errorf("rename: %+v, %+v", got, f.device(lamp))
	}
	if f.sent("ZbName 0xE1A7,Küche") != 1 {
		t.Errorf("commands = %v", f.bridge.Commands())
	}
}

func TestRefreshDevice(t *testing.T) {
	f := start(t)
	before := f.sent("ZbInfo 0xE1A7")
	if got := f.run(t, lamp, f.RefreshDevice(lamp)); got.Phase != state.Idle || f.sent("ZbInfo 0xE1A7") != before+1 {
		t.Errorf("refresh: %+v", got)
	}
}

// Values that the bridge does not know are read from the device at the start.
func TestMissingValuesAreRead(t *testing.T) {
	on, level, ct := 1, 30, 300
	const id, sensor = "0x0000000000000003", "0x0000000000000004"
	f := startWith(t, nil, func(b *simbridge.Bridge, _ *Timeouts) {
		b.Join(simbridge.Device{Short: "0x0003", IEEE: id, Power: &on, Dimmer: &level, CT: &ct, Forgotten: true, Config: []string{"O01", "L01.2"}})
		b.Join(simbridge.Device{Short: "0x0004", IEEE: sensor})
	})
	f.eventually(t, "values", func() bool { d := f.device(id); return d.Power != nil && d.Dimmer != nil && d.CT != nil })
	if d := f.device(id); !*d.Power || *d.Dimmer != 30 || *d.CT != 300 || d.Command.Kind != "" {
		t.Errorf("device = %+v", d)
	}
	// Known values are not read, and neither are devices of unknown type.
	if n := f.sent("ZbSend"); n != 3 {
		t.Errorf("%d commands: %v", n, f.bridge.Commands())
	}
}

func TestRefreshReadsTheDevice(t *testing.T) {
	on := 1
	const id, silent = "0x0000000000000003", "0x0000000000000004"
	f := startWith(t, nil, func(b *simbridge.Bridge, _ *Timeouts) {
		b.Join(simbridge.Device{Short: "0x0003", IEEE: id, Power: &on, Config: []string{"L01.1"}}) // never reports a brightness
		b.Join(simbridge.Device{Short: "0x0004", IEEE: silent, Silent: true, Config: []string{"L01.1"}})
	})
	f.eventually(t, "details", func() bool { return f.device(id).Light != nil && f.device(silent).Light != nil })
	before := f.sent(`ZbSend {"Device":"0x0003","Read":{"Power":true}}`)
	if got := f.run(t, id, f.RefreshDevice(id)); got.Phase != state.Idle || f.sent(`ZbSend {"Device":"0x0003","Read":{"Power":true}}`) != before+1 {
		t.Errorf("refresh: %+v, %v", got, f.bridge.Commands())
	}
	if got := f.run(t, silent, f.RefreshDevice(silent)); got.Error != "No answer from the device." {
		t.Errorf("silent device: %+v", got)
	}
}

// The type set by the user outlasts a probe that reports the color cluster.
func TestSetLight(t *testing.T) {
	on, level, ct := 1, 30, 300
	const id = "0x0000000000000003"
	f := startWith(t, nil, func(b *simbridge.Bridge, _ *Timeouts) {
		b.Join(simbridge.Device{Short: "0x0003", IEEE: id, Name: "Converter", Power: &on, Dimmer: &level, CT: &ct,
			Endpoints: []simbridge.Endpoint{{ID: 15, Input: []string{"0x0006", "0x0008", "0x0300"}}}})
	})
	f.eventually(t, "values", func() bool { return f.device(id).HasColorTemperature() })
	if err := f.SetLight(id, 6); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown type = %v", err)
	}
	if got := f.run(t, id, f.SetLight(id, 1)); got.Phase != state.Idle || f.sent("ZbLight 0x0003,1") != 1 {
		t.Fatalf("set: %+v, %v", got, f.bridge.Commands())
	}
	for _, step := range []struct { // in this order: only the probe reports the clusters
		name string
		run  func(string) error
	}{{"probe", f.Probe}, {"refresh", f.RefreshDevice}} {
		if got := f.run(t, id, step.run(id)); got.Phase != state.Idle {
			t.Errorf("%s: %+v", step.name, got)
		}
		if d := f.device(id); d.HasColorTemperature() || !d.Dimmable() || !d.HasInput(state.ClusterColor) {
			t.Errorf("after %s: %+v", step.name, d)
		}
	}
}

func TestProbe(t *testing.T) {
	f := start(t)
	if e := f.device(lamp).Endpoints; len(e) != 2 || e[0].Clusters != nil {
		t.Fatalf("before the probe: %+v", e)
	}
	// Endpoint 242 is listed, but not described.
	if got := f.run(t, lamp, f.Probe(lamp)); got.Phase != state.Idle {
		t.Errorf("probe: %+v", got)
	}
	endpoints := f.device(lamp).Endpoints
	if len(endpoints) != 2 || endpoints[0].ID != 15 || !slices.Equal(endpoints[0].Clusters.Input, []string{"0x0006", "0x0008"}) || endpoints[1].Clusters != nil {
		t.Errorf("endpoints = %+v", endpoints)
	}
	f.eventually(t, "saved clusters", func() bool {
		table := f.saved.Load()
		return table != nil && len((*table)[lamp][15].Output) == 1
	})
	if got := f.run(t, quiet, f.Probe(quiet)); got.Error != "No answer from the device." {
		t.Errorf("silent device: %+v", got)
	}
}

func TestIncompleteProbe(t *testing.T) {
	f := start(t)
	f.bridge.Join(simbridge.Device{Short: "0x0003", IEEE: "0x000D6F0000000003",
		Endpoints: []simbridge.Endpoint{{ID: 1, Input: []string{"0x0006"}}, {ID: 2}}})
	const id = "0x000D6F0000000003"
	f.eventually(t, "new device", func() bool { d := f.device(id); return len(d.Endpoints) == 2 && d.Endpoints[0].Clusters != nil })
	got := f.run(t, id, f.Probe(id))
	if got.Error != "The device did not describe all of its endpoints." || f.device(id).Endpoints[0].Clusters == nil {
		t.Errorf("probe: %+v", got)
	}
}

// Clusters of the last run are there without a new probe.
func TestClustersFromFile(t *testing.T) {
	f := startWith(t, state.ClusterTable{lamp: {15: {Input: []string{"0x0006"}}}}, nil)
	if e := f.device(lamp).Endpoints; len(e) != 2 || e[0].Clusters == nil || e[0].Clusters.Input[0] != "0x0006" {
		t.Errorf("endpoints = %+v", e)
	}
	if f.sent("ZbProbe") != 0 {
		t.Error("probed without being asked")
	}
}

func (f fixture) pairing(t *testing.T, err error) state.Pairing {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	f.eventually(t, "pairing result", func() bool { return f.store.Bridge().Pairing.Command.Phase != state.Running })
	return f.store.Bridge().Pairing
}

func TestPairing(t *testing.T) {
	f := startWith(t, nil, func(_ *simbridge.Bridge, timeouts *Timeouts) { timeouts.Window = time.Minute })
	if p := f.pairing(t, f.PermitJoin(false)); p.Open || p.Command.Phase != state.Idle {
		t.Errorf("close a closed network: %+v", p)
	}
	if p := f.pairing(t, f.PermitJoin(true)); !p.Open || p.Command.Phase != state.Idle || time.Until(p.Until) < 50*time.Second {
		t.Errorf("open: %+v", p)
	}
	const id = "0x000D6F0000000004"
	f.bridge.Join(simbridge.Device{Short: "0x0004", IEEE: id, Name: "New", Model: "Plug",
		Endpoints: []simbridge.Endpoint{{ID: 1, Input: []string{"0x0006"}}}})
	f.eventually(t, "paired device with details", func() bool {
		d := f.device(id)
		return d.Model == "Plug" && len(d.Endpoints) == 1 && d.Endpoints[0].Clusters != nil
	})
	if p := f.store.Bridge().Pairing; !slices.Equal(p.Found, []string{id}) {
		t.Errorf("found = %v", p.Found)
	}
	if p := f.pairing(t, f.PermitJoin(false)); p.Open || p.Command.Phase != state.Idle || len(p.Found) != 1 {
		t.Errorf("close: %+v", p)
	}
}

func TestPairingEnds(t *testing.T) {
	t.Run("without a message", func(t *testing.T) {
		f := start(t) // the bridge would close after a minute, the service expects 400 ms
		f.pairing(t, f.PermitJoin(true))
		f.eventually(t, "end", func() bool { return !f.store.Bridge().Pairing.Open })
	})
	t.Run("message of the bridge", func(t *testing.T) {
		f := startWith(t, nil, func(b *simbridge.Bridge, timeouts *Timeouts) {
			b.SetWindow(200 * time.Millisecond)
			timeouts.Window = time.Minute
		})
		f.pairing(t, f.PermitJoin(true))
		f.eventually(t, "end", func() bool { return !f.store.Bridge().Pairing.Open })
	})
	t.Run("offline", func(t *testing.T) {
		f := startWith(t, nil, func(_ *simbridge.Bridge, timeouts *Timeouts) { timeouts.Window = time.Minute })
		f.pairing(t, f.PermitJoin(true))
		f.bridge.SetOnline(false)
		f.eventually(t, "end", func() bool { return !f.store.Bridge().Pairing.Open })
		if err := f.PermitJoin(true); !errors.Is(err, ErrUnavailable) {
			t.Errorf("offline: %v", err)
		}
	})
	t.Run("no answer", func(t *testing.T) {
		f := start(t)
		f.bridge.SetMute(true)
		if p := f.pairing(t, f.PermitJoin(true)); p.Open || p.Command.Error != "No answer from the bridge." {
			t.Errorf("pairing = %+v", p)
		}
	})
}

func TestRefresh(t *testing.T) {
	f := start(t)
	lists := f.sent("ZbStatus1")
	if err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	f.eventually(t, "new list", func() bool { return f.sent("ZbStatus1") > lists })
	f.bridge.SetOnline(false)
	f.eventually(t, "offline", func() bool { return !f.store.Bridge().Controllable() })
	if err := f.Refresh(); !errors.Is(err, ErrUnavailable) {
		t.Errorf("offline: %v", err)
	}
}

// Users do not wait for automatic queries.
func TestUserCommandsGoFirst(t *testing.T) {
	topics, _ := tasmota.NewTopics("bridge", tasmota.DefaultFullTopic, tasmota.DefaultPrefixes)
	var order []string
	var q *queue
	q = newQueue(topics, func(_ context.Context, _, payload string) error {
		order = append(order, payload)
		go q.handle(tasmota.Message{})
		return nil
	}, time.Second, slog.New(slog.DiscardHandler))
	var results []<-chan error
	for _, short := range []string{"background 1", "background 2", "user"} {
		result, err := q.add(&job{timeout: time.Second, background: strings.HasPrefix(short, "b"), prepare: func() (request, error) {
			return request{command: tasmota.DeviceInfo(short), match: func(tasmota.Message) (bool, error) { return true, nil }}, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		results = append(results, result)
	}
	go q.run(t.Context())
	for _, result := range results {
		if err := <-result; err != nil {
			t.Error(err)
		}
	}
	if want := []string{"user", "background 1", "background 2"}; !slices.Equal(order, want) {
		t.Errorf("order = %v", order)
	}
}

func TestStats(t *testing.T) {
	f := start(t)
	f.eventually(t, "idle", func() bool { stats := f.Stats(); return !stats.Reading && stats.Running == "" })
	before := f.Stats()
	if before.LastMessage.IsZero() || before.LastAnswer.IsZero() || before.Failed != 0 {
		t.Errorf("before: %+v", before)
	}
	if err := f.Power(quiet, tasmota.PowerOn); err != nil {
		t.Fatal(err)
	}
	f.eventually(t, "running", func() bool { return f.Stats().Running == "ZbSend" })
	f.eventually(t, "failure", func() bool { return f.Stats().Failed == 1 })
	if after := f.Stats(); after.LastFailure.Command != "ZbSend" || after.LastFailure.Error != ErrTimeout.Error() || after.LastFailure.At.IsZero() {
		t.Errorf("after: %+v", after)
	}
	if err := f.Refresh(); err != nil || !f.Stats().Reading {
		t.Errorf("refresh: %v, %+v", err, f.Stats())
	}
	f.eventually(t, "read again", func() bool { return !f.Stats().Reading })
	if again := f.Stats(); again.Succeeded <= before.Succeeded {
		t.Errorf("again: %+v", again)
	}
}

// A battery device that does not answer is asleep rather than broken.
func TestSleepingDevice(t *testing.T) {
	battery := []tasmota.Value{{Endpoint: 1, Name: "BatteryPercentage", Text: "80"}}
	const hint = "No answer: the device is probably asleep. Press its button briefly, then try again right away."
	for name, test := range map[string]struct {
		input  []string
		values []tasmota.Value
		want   string
	}{
		"battery reported":     {nil, battery, hint},
		"battery cluster":      {[]string{"0x0000", "0x0001", "0x0500"}, nil, hint},
		"switch with cluster":  {[]string{"0x0001", "0x0006"}, nil, "No answer from the device."},
		"nothing on a battery": {[]string{"0x0000"}, nil, "No answer from the device."},
	} {
		t.Run(name, func(t *testing.T) {
			f := startWith(t, state.ClusterTable{quiet: {1: {Input: test.input}}}, nil)
			f.store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", Endpoints: []int{1}, Values: test.values})
			if got := f.run(t, quiet, f.ReadBindings(quiet)); got.Error != test.want {
				t.Errorf("bindings: %+v", got)
			}
			if got := f.run(t, quiet, f.Probe(quiet)); got.Error != test.want {
				t.Errorf("probe: %+v", got)
			}
		})
	}
}
