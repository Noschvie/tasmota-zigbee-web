// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package knx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/commands"
	"github.com/noschvie/tasmota-zigbee-web/internal/config"
	"github.com/noschvie/tasmota-zigbee-web/internal/live"
	"github.com/noschvie/tasmota-zigbee-web/internal/simknx"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

const (
	lamp  = "0x000D6F00AABBCCDD"
	other = "0x000D6F00AABBCC07"
)

// fakeCommands are lamps that follow at once, unless they are held.
type fakeCommands struct {
	store *state.Store
	mu    sync.Mutex
	calls []string
	err   error
}

func (f *fakeCommands) run(id, call string, report tasmota.DeviceReport) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	if f.err == nil {
		device, _, _ := f.store.Device(id)
		report.ShortAddress = device.ShortAddress
		f.store.Report(report)
	}
	return f.err
}

func (f *fakeCommands) Power(id string, power tasmota.Power) error {
	on := power == tasmota.PowerOn
	return f.run(id, string(power), tasmota.DeviceReport{Power: &on})
}

func (f *fakeCommands) Dimmer(id string, percent int) error {
	on, raw := percent > 0, tasmota.DimmerRaw(percent)
	return f.run(id, fmt.Sprint(percent), tasmota.DeviceReport{Power: &on, Dimmer: &raw})
}

func (f *fakeCommands) Dim(id string, up bool, percent int) error {
	return f.run(id, fmt.Sprintf("dim %v %d", up, percent), tasmota.DeviceReport{})
}

func (f *fakeCommands) DimStop(id string) error {
	return f.run(id, "stop", tasmota.DeviceReport{})
}

func (f *fakeCommands) made() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

type fixture struct {
	BridgeLinks
	State    *state.Store
	gateway  *simknx.Gateway
	commands *fakeCommands
	saved    func() Links
	full     *atomic.Bool // the disk
}

var full = Link{Switch: At("1/1/1"), SwitchStatus: At("1/1/2"), Brightness: At("1/1/3"), BrightnessStatus: At("1/1/4")}

func start(t *testing.T, links Links, prepare func(*Module, *simknx.Gateway), bridges ...Bridge) fixture {
	t.Helper()
	gateway := simknx.New(
		simknx.Point{Address: "1/1/1", DPT: "1.001", Title: "Switch", Seen: true},
		simknx.Point{Address: "1/1/2", DPT: "1.001"},
		simknx.Point{Address: "1/1/3", DPT: "5.001", Seen: true},
		simknx.Point{Address: "1/1/4", DPT: "5.001"},
		simknx.Point{Address: "1/1/5", DPT: "1.001"},
		simknx.Point{Address: "1/1/6", DPT: "9.001", Seen: true},
		simknx.Point{Address: "1/1/7", DPT: "3.007", Seen: true},
		simknx.Point{Address: "1/2/1", DPT: "1.019"},
		simknx.Point{Address: "1/2/2", DPT: "openClose"},
		simknx.Point{Address: "1/2/3", DPT: "1.005"})
	server := httptest.NewServer(gateway)
	t.Cleanup(server.Close)
	address, _ := url.Parse(server.URL)
	hub := live.NewHub()
	store := state.New("bridge", nil, nil, hub.Publish)
	off, raw := false, 254
	store.UpdateBridge(func(b *state.Bridge) { b.BrokerConnected, b.Presence, b.Ready = true, state.Online, true })
	store.Report(tasmota.DeviceReport{ShortAddress: "0x0001", IEEEAddress: lamp, Name: "Lamp", Power: &off, Dimmer: &raw})
	store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", IEEEAddress: other, Name: "Other", Power: &off})
	fake := &fakeCommands{store: store}
	var mu sync.Mutex
	var stored Links
	full := new(atomic.Bool)
	saved := func() Links { mu.Lock(); defer mu.Unlock(); return stored }
	module := New(config.KNXConfig{URL: address, ClientID: simknx.ClientID, ClientSecret: simknx.ClientSecret},
		Dependencies{Logger: slog.New(slog.DiscardHandler), Bridges: append(bridges, Bridge{Name: "bridge", State: store, Commands: fake, Live: hub, Links: links,
			Save: func(l Links) error {
				if full.Load() {
					return errors.New("disk full")
				}
				mu.Lock()
				defer mu.Unlock()
				stored = l
				return nil
			}})})
	module.timing.retryMin, module.timing.retryMax, module.timing.resync = 20*time.Millisecond, 50*time.Millisecond, 30*time.Millisecond
	if prepare != nil {
		prepare(module, gateway)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- module.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return fixture{module.Of("bridge"), store, gateway, fake, saved, full}
}

func (f fixture) eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s; status %+v; link %+v; calls %v; writes %v", what, f.Status(), f.Link(lamp), f.commands.made(), f.gateway.Writes())
		}
	}
}

func (f fixture) following(t *testing.T, address string) {
	t.Helper()
	f.eventually(t, "following "+address, func() bool {
		_, n := f.gateway.Connections(address)
		return n == 1 && f.Status().Connected
	})
}

func (f fixture) written(t *testing.T, want ...simknx.Write) {
	t.Helper()
	f.eventually(t, fmt.Sprint("written ", want), func() bool { return reflect.DeepEqual(f.gateway.Writes(), want) })
}

func (f fixture) called(t *testing.T, want ...string) {
	t.Helper()
	f.eventually(t, fmt.Sprint("called ", want), func() bool { return slices.Equal(f.commands.made(), want) })
}

func TestCommandsAndStatus(t *testing.T) {
	f := start(t, Links{lamp: full}, nil)
	// The state is sent after the start; the lamp is off, so its brightness is 0.
	want := []simknx.Write{{Address: "1/1/2", Value: "0"}, {Address: "1/1/4", Value: "0"}}
	f.written(t, want...)
	f.following(t, "1/1/1")

	f.gateway.Telegram("1/1/3", 40)
	want = append(want, simknx.Write{Address: "1/1/2", Value: "1"}, simknx.Write{Address: "1/1/4", Value: "40"})
	f.written(t, want...)
	f.gateway.Telegram("1/1/1", false)
	want = append(want, simknx.Write{Address: "1/1/2", Value: "0"}, simknx.Write{Address: "1/1/4", Value: "0"})
	f.written(t, want...)
	f.gateway.Telegram("1/1/1", true)
	want = append(want, simknx.Write{Address: "1/1/2", Value: "1"}, simknx.Write{Address: "1/1/4", Value: "40"})
	f.written(t, want...)
	f.gateway.Telegram("1/1/3", 0) // off, and the lamp keeps its brightness
	f.called(t, "40", "off", "on", "off")

	link := f.Link(lamp)
	if link.SwitchState.Title != "Switch" || link.SwitchState.Value != "On" || link.BrightnessState.Value != "0 %" {
		t.Errorf("link = %+v", link)
	}
	// Nothing is written to an address that carries commands, so there is no loop.
	for _, write := range f.gateway.Writes() {
		if write.Address == full.Switch.Address || write.Address == full.Brightness.Address {
			t.Errorf("command written: %v", write)
		}
	}
}

// The debug log shows the way of a telegram: from the bus, to the lamp and back.
func TestDebugLog(t *testing.T) {
	var mu sync.Mutex
	var out strings.Builder
	f := start(t, Links{lamp: {Switch: At("1/1/1"), SwitchStatus: At("1/1/2"), Dimming: At("1/1/7")}}, func(m *Module, _ *simknx.Gateway) {
		m.Logger = slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) {
			mu.Lock()
			defer mu.Unlock()
			return out.Write(p)
		}), &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	f.following(t, "1/1/1")
	f.following(t, "1/1/7")
	mu.Lock()
	connected := out.String()
	mu.Unlock()
	if line := `msg="connected to the KNX gateway" url=` + f.module.client.URL.String() + " client=" + simknx.ClientID + " devices=1"; !strings.Contains(connected, line) {
		t.Errorf("%s is missing in the log:\n%s", line, connected)
	}
	for _, step := range []struct {
		address string
		value   any
		lines   []string
	}{
		{"1/1/1", true, []string{`msg="KNX telegram received" address=1/1/1 name=Switch dpt=1.001 value=true meaning=On`,
			`msg="command for KNX telegram given" device=` + lamp + ` name=Lamp command=on afterMs=`,
			`msg="KNX status sent" address=1/1/2 name="" value=On device=` + lamp}},
		{"1/1/7", 9, []string{"value=9 meaning=Brighter", `command="brighter by up to 100 %"`}},
		{"1/1/7", 8, []string{"value=8 meaning=Stop", `command="stop dimming"`}},
	} {
		f.gateway.Telegram(step.address, step.value)
		for _, line := range step.lines {
			f.eventually(t, line, func() bool { mu.Lock(); defer mu.Unlock(); return strings.Contains(out.String(), line) })
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Contains(out.String(), simknx.ClientSecret) {
		t.Error("the client secret is in the log")
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestBrightnessWhenSwitchedOn(t *testing.T) {
	link := full
	link.OnBrightness = 20
	f := start(t, Links{lamp: link}, nil)
	f.following(t, "1/1/1")
	for i, step := range []struct {
		address string
		value   any
		want    string
	}{{"1/1/1", true, "20"}, {"1/1/3", 70, "70"}, {"1/1/1", true, "20"}, {"1/1/1", false, "off"}} {
		f.gateway.Telegram(step.address, step.value)
		f.eventually(t, step.want, func() bool { calls := f.commands.made(); return len(calls) == i+1 && calls[i] == step.want })
	}
}

func TestDimming(t *testing.T) {
	f := start(t, Links{lamp: {Switch: At("1/1/1"), Dimming: At("1/1/7")}}, nil)
	f.following(t, "1/1/7")
	var want []string
	for _, step := range []struct {
		value       any
		call, shown string
	}{ // decoded by the gateway, or a number from older ones
		{`{"increase":true,"stepCode":1}`, "dim true 100", "Brighter"},
		{`{"increase":true,"stepCode":0}`, "stop", "Stop"},
		{9, "dim true 100", "Brighter"}, {8, "stop", "Stop"}, {1, "dim false 100", "Darker"}, {0, "stop", "Stop"},
		{12, "dim true 12", "Brighter"}, {`{"increase":false,"stepCode":7}`, "dim false 1", "Darker"},
	} {
		f.gateway.Telegram("1/1/7", step.value)
		want = append(want, step.call)
		f.called(t, want...)
		if got := f.Link(lamp).DimmingState.Value; got != step.shown {
			t.Errorf("%v: shown %q", step.value, got)
		}
	}
	for _, value := range []any{16, -1, "true", `{"increase":true}`, `{"stepCode":1}`, `{"increase":true,"stepCode":8}`} {
		f.gateway.Telegram("1/1/7", 0)
		want = append(want, "stop")
		f.called(t, want...)
		f.gateway.Telegram("1/1/7", value)
		f.eventually(t, fmt.Sprint("refused ", value), func() bool { return strings.Contains(f.Link(lamp).DimmingState.Problem, "no value for dimming") })
	}
	f.called(t, want...)
}

// The lamp follows the finger, also while another command is running.
func TestDimmingDoesNotWait(t *testing.T) {
	f := start(t, Links{lamp: {Switch: At("1/1/1"), Dimming: At("1/1/7")}}, nil)
	f.following(t, "1/1/7")
	f.State.BeginCommand(lamp, state.Refresh)
	f.gateway.Telegram("1/1/1", true)
	f.eventually(t, "waiting", func() bool { return f.Link(lamp).SwitchState.Value == "On" })
	f.gateway.Telegram("1/1/7", 9)
	f.called(t, "dim true 100")
	f.gateway.Telegram("1/1/7", 0)
	f.called(t, "dim true 100", "stop")
	f.State.EndCommand(lamp, "")
	f.gateway.Telegram("1/1/1", false)
	f.called(t, "dim true 100", "stop", "off") // "on" was replaced by dimming
}

func TestDimmingInTheWrongOrder(t *testing.T) {
	f := start(t, Links{lamp: {Dimming: At("1/1/7")}}, nil)
	f.following(t, "1/1/7")
	now := time.Now()
	f.gateway.TelegramAt("1/1/7", 0, now)
	f.gateway.TelegramAt("1/1/7", 9, now.Add(-200*time.Millisecond)) // its start, late
	f.gateway.TelegramAt("1/1/7", 1, now.Add(time.Second))
	f.eventually(t, "start", func() bool { return slices.Contains(f.commands.made(), "dim false 100") })
	if calls := f.commands.made(); slices.Contains(calls, "dim true 100") {
		t.Errorf("calls = %v", calls)
	}
}

// The data type decides which value means "open".
func TestContacts(t *testing.T) {
	const door = "0x000D6F00AABBCC09"
	f := start(t, nil, nil)
	report := func(name, text string) {
		f.State.Report(tasmota.DeviceReport{ShortAddress: "0x0009", IEEEAddress: door, Name: "Door", Model: "SNZB-04P", Live: true,
			Values: []tasmota.Value{{Endpoint: 1, Name: name, Text: text}}})
	}
	report("BatteryPercentage", "100")
	if err := f.SetLink(door, Link{Contact: At("1/2/1"), Housing: At("1/2/2")}); err != nil {
		t.Fatal(err)
	}
	f.eventually(t, "connected", func() bool { return f.Status().Connected })
	var want []simknx.Write // nothing before the first report
	for _, step := range []struct{ name, text, address, value, shown string }{
		{"Contact", "1", "1/2/1", "1", "Open (1)"}, {"Contact", "0", "1/2/1", "0", "Closed (0)"},
		{"FC11/2000", "1", "1/2/2", "0", "Open (0)"}, {"FC11/2000", "0", "1/2/2", "1", "Closed (1)"},
	} {
		report(step.name, step.text)
		report(step.name, step.text) // the sensor says it twice
		report("Tamper", "0")        // not the housing of this model
		want = append(want, simknx.Write{Address: step.address, Value: step.value})
		f.written(t, want...)
		f.eventually(t, step.shown, func() bool {
			link := f.Link(door)
			return link.ContactState.Value == step.shown || link.HousingState.Value == step.shown
		})
	}

	if err := f.SetLink(door, Link{Housing: At("1/2/3")}); err != nil { // alarm
		t.Fatal(err)
	}
	report("FC11/2000", "1")
	f.eventually(t, "alarm", func() bool { return slices.Contains(f.gateway.Writes(), simknx.Write{Address: "1/2/3", Value: "1"}) })
	if err := f.SetLink(lamp, Link{Switch: At("1/2/3")}); !errors.Is(err, commands.ErrInvalid) {
		t.Errorf("a contact switches a lamp: %v", err)
	}
	if err := f.SetLink(door, Link{Contact: At("1/1/6")}); err != nil {
		t.Fatal(err)
	}
	f.eventually(t, "wrong type", func() bool { return strings.Contains(f.Link(door).ContactState.Problem, "a contact needs 1.019") })
}

func TestOldTelegramIsIgnored(t *testing.T) {
	f := start(t, Links{lamp: full}, nil)
	f.following(t, "1/1/1")
	f.gateway.TelegramAt("1/1/1", true, time.Now().Add(-2*time.Minute))
	f.gateway.Telegram("1/1/3", 70)
	f.called(t, "70")
}

func TestReconnectSwitchesNothing(t *testing.T) {
	f := start(t, Links{lamp: full}, nil)
	f.following(t, "1/1/1")
	f.eventually(t, "first status", func() bool { return len(f.gateway.Writes()) == 2 })
	f.gateway.Telegram("1/1/1", true)
	f.called(t, "on")
	f.eventually(t, "status", func() bool { return len(f.gateway.Writes()) == 4 })
	f.gateway.Restart() // also forgets the tokens
	f.eventually(t, "second connection", func() bool { n, _ := f.gateway.Connections(""); return n >= 2 })
	f.following(t, "1/1/1")
	f.gateway.Telegram("1/1/1", false)
	f.called(t, "on", "off")
	f.eventually(t, "status with a new token", func() bool { return len(f.gateway.Writes()) == 6 })
}

// The next connection is there before the token of the first one expires.
func TestRenewalLosesNothing(t *testing.T) {
	f := start(t, Links{lamp: {Switch: At("1/1/1")}}, func(_ *Module, g *simknx.Gateway) { g.SetTokenLife(400 * time.Millisecond) })
	f.following(t, "1/1/1")
	var want []string
	for i := 0; ; i++ {
		total, _ := f.gateway.Connections("")
		if total >= 4 {
			break
		}
		if i > 1000 {
			t.Fatal("connection not renewed")
		}
		if _, following := f.gateway.Connections("1/1/1"); following == 0 {
			t.Fatal("nobody followed the address during the renewal")
		}
		power := []string{"on", "off"}[i%2]
		f.gateway.Telegram("1/1/1", power == "on")
		want = append(want, power)
		f.eventually(t, "telegram", func() bool { return len(f.commands.made()) >= len(want) })
	}
	f.called(t, want...)
}

func TestAddressWithoutTelegram(t *testing.T) {
	f := start(t, Links{lamp: {Switch: At("1/1/5")}}, nil)
	f.eventually(t, "waiting", func() bool { return f.Link(lamp).SwitchState.Waiting })
	f.gateway.Telegram("1/1/5", true) // makes the address known
	f.following(t, "1/1/5")
	f.gateway.Telegram("1/1/5", false)
	f.called(t, "off")
	f.eventually(t, "not waiting", func() bool { return !f.Link(lamp).SwitchState.Waiting })
}

func TestWrongAddresses(t *testing.T) {
	f := start(t, Links{lamp: {Switch: At("1/1/6"), Brightness: At("9/1/1")}}, nil)
	f.eventually(t, "problems", func() bool {
		l := f.Link(lamp)
		return strings.Contains(l.SwitchState.Problem, "data type is 9.001") && strings.Contains(l.BrightnessState.Problem, "does not know")
	})
	f.following(t, "1/1/6")
	f.gateway.Telegram("1/1/6", 21.5)
	f.eventually(t, "value refused", func() bool { return strings.Contains(f.Link(lamp).SwitchState.Problem, "no value for switching") })
	if calls := f.commands.made(); len(calls) > 0 {
		t.Errorf("calls = %v", calls)
	}
}

func TestProblemsOfTheGateway(t *testing.T) {
	t.Run("client", func(t *testing.T) {
		var mu sync.Mutex
		var out strings.Builder
		logged := func() string { mu.Lock(); defer mu.Unlock(); return out.String() }
		f := start(t, Links{lamp: full}, func(m *Module, _ *simknx.Gateway) {
			m.client.ClientSecret = "wrong-one"
			m.Logger = slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) {
				mu.Lock()
				defer mu.Unlock()
				return out.Write(p)
			}), nil))
		})
		f.eventually(t, "problem", func() bool { return strings.Contains(f.Status().Problem, "does not accept KNX_CLIENT_ID") })
		if strings.Contains(f.Status().Problem, "wrong-one") {
			t.Error("the problem repeats the secret")
		}
		line := `msg="no connection to the KNX gateway" url=` + f.module.client.URL.String() + " error="
		f.eventually(t, line, func() bool { return strings.Contains(logged(), line) })
		if strings.Contains(logged(), "wrong-one") {
			t.Error("the log repeats the secret")
		}
	})
	t.Run("no write scope", func(t *testing.T) {
		f := start(t, Links{lamp: full}, func(_ *Module, g *simknx.Gateway) { g.SetScopes("read", "manage") })
		f.eventually(t, "problem", func() bool { return strings.Contains(f.Link(lamp).SwitchStatusState.Problem, `scope "write"`) })
		f.following(t, "1/1/1") // commands work all the same
		f.gateway.Telegram("1/1/1", true)
		f.called(t, "on")
	})
	t.Run("bus", func(t *testing.T) {
		f := start(t, Links{lamp: full}, func(_ *Module, g *simknx.Gateway) { g.SetFailing(true) })
		f.eventually(t, "problem", func() bool { return strings.Contains(f.Link(lamp).SwitchStatusState.Problem, "read-only") })
		f.gateway.SetFailing(false)
		f.eventually(t, "status", func() bool { // in any order
			writes := f.gateway.Writes()
			return len(writes) == 2 && slices.Contains(writes, simknx.Write{Address: "1/1/2", Value: "0"}) &&
				slices.Contains(writes, simknx.Write{Address: "1/1/4", Value: "0"})
		})
	})
}

func TestBusyDeviceGetsTheLastTelegram(t *testing.T) {
	f := start(t, Links{lamp: full}, nil)
	f.following(t, "1/1/1")
	f.State.BeginCommand(lamp, state.Refresh)
	for _, percent := range []int{10, 20, 30} {
		f.gateway.Telegram("1/1/3", percent)
	}
	f.gateway.Telegram("1/1/1", true) // does not replace the brightness
	f.eventually(t, "telegrams", func() bool { return f.Link(lamp).SwitchState.Value == "On" })
	if calls := f.commands.made(); len(calls) > 0 {
		t.Errorf("busy, but calls = %v", calls)
	}
	f.State.EndCommand(lamp, "")
	f.called(t, "30")
}

func TestDroppedTelegram(t *testing.T) {
	f := start(t, Links{lamp: full}, func(m *Module, _ *simknx.Gateway) { m.timing.maxWait = 10 * time.Millisecond })
	f.following(t, "1/1/1")
	f.State.BeginCommand(lamp, state.Probe)
	f.gateway.Telegram("1/1/1", true)
	f.eventually(t, "dropped", func() bool { return strings.Contains(f.Link(lamp).Dropped, "still running") })
	f.State.EndCommand(lamp, "")

	f.commands.mu.Lock()
	f.commands.err = commands.ErrUnavailable
	f.commands.mu.Unlock()
	f.gateway.Telegram("1/1/1", true)
	f.eventually(t, "offline", func() bool { return strings.Contains(f.Link(lamp).Dropped, "bridge is not available") })
	f.commands.mu.Lock()
	f.commands.err = nil
	f.commands.mu.Unlock()
	f.gateway.Telegram("1/1/1", false)
	f.eventually(t, "carried out", func() bool { return f.Link(lamp).Dropped == "" })
	f.called(t, "on", "off") // the dropped ones are not repeated
}

func TestSetLink(t *testing.T) {
	f := start(t, nil, nil)
	if err := f.SetLink(lamp, Link{Switch: At(" 01/1/001 "), SwitchStatus: At("1/1/2")}); err != nil {
		t.Fatal(err)
	}
	want := Links{lamp: {Switch: Ref{"id-1-1-1", "GA-1-1-1", "1/1/1"}, SwitchStatus: Ref{"id-1-1-2", "GA-1-1-2", "1/1/2"}}}
	f.eventually(t, "saved with the datapoints", func() bool { return reflect.DeepEqual(f.saved(), want) })
	f.following(t, "1/1/1") // without a new connection
	f.written(t, simknx.Write{Address: "1/1/2", Value: "0"})

	for name, test := range map[string]struct {
		link Link
		want string
	}{
		"too bright":        {Link{Switch: At("1/1/5"), OnBrightness: 101}, "between 1 and 100"},
		"nothing to switch": {Link{Brightness: At("1/1/3"), OnBrightness: 20}, "needs a group address"},
		"no address":        {Link{Switch: At("1/1")}, "not a group address"},
		"out of range":      {Link{Switch: At("1/8/1")}, "not a group address"},
		"twice":             {Link{Switch: At("1/1/5"), SwitchStatus: At("1/1/5")}, "only once"},
		"status is command": {Link{SwitchStatus: At("1/1/1")}, "already used by Lamp"},
		"command is status": {Link{Switch: At("1/1/2")}, "already used by Lamp"},
		"status twice":      {Link{SwitchStatus: At("1/1/2")}, "already used by Lamp"},
	} {
		if err := f.SetLink(other, test.link); !errors.Is(err, commands.ErrInvalid) || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := f.SetLink(other, Link{Switch: At("1/1/1")}); err != nil { // one button for two lamps
		t.Fatal(err)
	}
	f.gateway.Telegram("1/1/1", true)
	f.called(t, "on", "on")

	f.full.Store(true)
	if err := f.SetLink(other, Link{}); err == nil || f.Link(other).Link.Switch.Address == "" {
		t.Errorf("unsaved change applied: %v", err)
	}
	if err := f.SetLink("0x0000000000000009", Link{Switch: At("1/1/1")}); !errors.Is(err, commands.ErrUnknownDevice) {
		t.Errorf("unknown device: %v", err)
	}
}

func TestRemovedDeviceLosesItsLink(t *testing.T) {
	f := start(t, Links{lamp: full}, nil)
	f.following(t, "1/1/1")
	f.State.Remove(lamp)
	f.eventually(t, "link removed", func() bool { return f.Link(lamp).Link == Link{} })
	f.gateway.Telegram("1/1/1", true)
	if calls := f.commands.made(); len(calls) > 0 {
		t.Errorf("calls = %v", calls)
	}
}

// Files of older versions do not have it.
func TestDatapointIDIsAdded(t *testing.T) {
	f := start(t, Links{lamp: {Switch: Ref{ID: "id-1-1-1", Address: "1/1/1"}}}, nil)
	want := Links{lamp: {Switch: Ref{"id-1-1-1", "GA-1-1-1", "1/1/1"}}}
	f.eventually(t, "saved with the ID", func() bool { return reflect.DeepEqual(f.saved(), want) })
}

func TestDatapointGetsAnotherAddress(t *testing.T) {
	f := start(t, Links{lamp: full}, nil)
	f.following(t, "1/1/1")
	f.eventually(t, "status", func() bool { return len(f.gateway.Writes()) == 2 })
	f.gateway.Renumber("1/1/2", "7/1/2")
	f.gateway.Renumber("1/1/1", "1/1/2") // the address that was a status
	f.gateway.Telegram("1/1/2", true)    // works at once
	f.called(t, "on")
	f.eventually(t, "status to the new address", func() bool {
		return slices.Contains(f.gateway.Writes(), simknx.Write{Address: "7/1/2", Value: "1"})
	})

	f.gateway.Restart()
	want := Link{Switch: Ref{"id-1-1-1", "GA-1-1-1", "1/1/2"}, SwitchStatus: Ref{"id-1-1-2", "GA-1-1-2", "7/1/2"}, Brightness: Ref{"id-1-1-3", "GA-1-1-3", "1/1/3"}, BrightnessStatus: Ref{"id-1-1-4", "GA-1-1-4", "1/1/4"}}
	f.eventually(t, "new addresses", func() bool { return f.Link(lamp).Link == want && f.saved()[lamp] == want })
	f.eventually(t, "following", func() bool { return !f.Link(lamp).SwitchState.Waiting && f.Status().Connected })
	f.gateway.Telegram("1/1/2", false)
	f.called(t, "on", "off")
}

func TestDatapointIsGone(t *testing.T) {
	f := start(t, Links{lamp: {Switch: At("1/1/1")}}, nil)
	f.following(t, "1/1/1")
	f.gateway.Renumber("1/1/1", "")
	f.gateway.Renumber("1/1/3", "1/1/1") // something else has the address now
	f.gateway.Restart()
	f.eventually(t, "problem", func() bool { return strings.Contains(f.Link(lamp).SwitchState.Problem, "datapoint is gone") })
	f.gateway.Telegram("1/1/1", true)
	if calls := f.commands.made(); len(calls) > 0 {
		t.Errorf("calls = %v", calls)
	}
}

// The devices of two bridges share the gateway and its addresses. The same
// device can be known to both.
func TestSeveralBridges(t *testing.T) {
	hub := live.NewHub()
	store := state.New("second", nil, nil, hub.Publish)
	on := true
	store.UpdateBridge(func(b *state.Bridge) { b.BrokerConnected, b.Presence, b.Ready = true, state.Online, true })
	store.Report(tasmota.DeviceReport{ShortAddress: "0x0009", IEEEAddress: lamp, Name: "Garage", Power: &on})
	fake := &fakeCommands{store: store}
	var mu sync.Mutex
	var stored []Links
	f := start(t, Links{lamp: {Switch: At("1/1/1"), SwitchStatus: At("1/1/2")}}, nil,
		Bridge{Name: "second", State: store, Commands: fake, Live: hub, Save: func(l Links) error {
			mu.Lock()
			defer mu.Unlock()
			stored = append(stored, l)
			return nil
		}})
	f.following(t, "1/1/1")
	f.written(t, simknx.Write{Address: "1/1/2", Value: "0"})
	f.eventually(t, "saved with the datapoints", func() bool { return f.saved() != nil })
	mu.Lock()
	if len(stored) != 0 {
		t.Errorf("unchanged links saved: %v", stored)
	}
	mu.Unlock()

	second := f.module.Of("second")
	if second.Link(lamp).Link != (Link{}) || second.Status().Linked != 0 || f.Status().Linked != 1 {
		t.Errorf("the link applies to both bridges: %+v", second.Link(lamp))
	}
	if err := second.SetLink(lamp, Link{SwitchStatus: At("1/1/2")}); !errors.Is(err, commands.ErrInvalid) || !strings.Contains(err.Error(), "already used by Lamp") {
		t.Errorf("status shared by two bridges: %v", err)
	}
	if err := second.SetLink(lamp, Link{Switch: At("1/1/1")}); err != nil { // one button for both
		t.Fatal(err)
	}
	f.gateway.Telegram("1/1/1", false)
	f.called(t, "off")
	f.eventually(t, "second bridge", func() bool { return slices.Equal(fake.made(), []string{"off"}) })

	store.Remove(lamp)
	f.eventually(t, "link removed", func() bool { return second.Status().Linked == 0 })
	if f.Status().Linked != 1 {
		t.Error("the link of the first bridge was removed as well")
	}
	mu.Lock()
	defer mu.Unlock()
	if last := stored[len(stored)-1]; len(last) != 0 {
		t.Errorf("saved %v", last)
	}
}
