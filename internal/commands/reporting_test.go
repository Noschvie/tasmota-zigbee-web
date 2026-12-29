// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package commands

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/noschvie/tasmota-zigbee-web/internal/simbridge"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

const remote = "0x0000000000000004"

func startWithRemote(t *testing.T) fixture {
	t.Helper()
	change := 5.0
	known := state.ClusterTable{
		remote: {1: {Input: []string{"0x0006", "0x0008"}, Output: []string{"0x0006"}}},
		lamp:   {15: {Input: []string{"0x0006", "0x0008"}}}}
	f := startWith(t, known, func(b *simbridge.Bridge, _ *Timeouts) {
		b.Join(simbridge.Device{Short: "0x0004", IEEE: remote,
			Endpoints: []simbridge.Endpoint{{ID: 1, Input: []string{"0x0006", "0x0008"}, Output: []string{"0x0006"}}},
			Reporting: map[string]simbridge.Reporting{"0008/0000": {MinInterval: 1, MaxInterval: 600, ReportableChange: &change}},
			Bindings: []simbridge.Binding{{Cluster: "0x0006", Endpoint: 1, ToDevice: simbridge.Coordinator, ToEndpoint: 1},
				{Cluster: "0x0008", Endpoint: 1, ToGroup: 7}, {Cluster: "0x0006", Endpoint: 1, ToDevice: lamp, ToEndpoint: 15}}})
	})
	f.eventually(t, "remote", func() bool { d := f.device(remote); return d.Complete() && d.ClustersKnown() })
	return f
}

func TestReadReporting(t *testing.T) {
	f := startWithRemote(t)
	if got := f.run(t, remote, f.ReadReporting(remote)); got.Phase != state.Idle {
		t.Fatalf("%+v", got)
	}
	d := f.device(remote)
	power, _ := d.FindReporting(tasmota.Target{Endpoint: 1, Cluster: 6})
	dimmer, ok := d.FindReporting(tasmota.Target{Endpoint: 1, Cluster: 8})
	if !power.Off() || !ok || dimmer.Off() || dimmer.Max != 600 || dimmer.Change != 5 || dimmer.At.IsZero() {
		t.Errorf("power %+v, dimmer %+v", power, dimmer)
	}
	if d.Bindings == nil || len(d.Bindings.List) != 3 || f.store.Bridge().IEEEAddress != simbridge.Coordinator {
		t.Errorf("bindings %+v, bridge %+v", d.Bindings, f.store.Bridge())
	}
	// A device that does not answer is only asked once.
	f.store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", Endpoints: []int{1}, Values: []tasmota.Value{{Endpoint: 1, Name: "Power", Text: "1"}, {Endpoint: 1, Name: "Dimmer", Text: "1"}}})
	if got := f.run(t, quiet, f.ReadReporting(quiet)); got.Phase != state.Failed || !strings.Contains(got.Error, "No answer") {
		t.Errorf("silent device: %+v", got)
	}
	asked := 0
	for _, command := range f.bridge.Commands() {
		if strings.Contains(command, "0x0002") && (strings.Contains(command, "ReadConfig") || strings.Contains(command, "ZbBindState")) {
			asked++
		}
	}
	if asked != 1 {
		t.Errorf("silent device asked %d times", asked)
	}
}

func TestSetReporting(t *testing.T) {
	f := startWithRemote(t)
	target := tasmota.Target{Endpoint: 1, Cluster: 6}
	r := tasmota.Reporting{Target: target, Min: 1, Max: 3600}
	if got := f.run(t, remote, f.SetReporting(remote, r)); got.Phase != state.Idle {
		t.Errorf("%+v", got)
	}
	if known, _ := f.device(remote).FindReporting(target); known.Reporting != r {
		t.Errorf("stored %+v", known)
	}
	r.Max = 60000 // the simulated device limits it
	if got := f.run(t, remote, f.SetReporting(remote, r)); got.Phase != state.Failed || !strings.Contains(got.Error, "other values") {
		t.Errorf("limited: %+v", got)
	}
	off, _ := tasmota.NoReporting(target)
	if got := f.run(t, remote, f.SetReporting(remote, off)); got.Phase != state.Idle {
		t.Errorf("off: %+v", got)
	}
	if known, _ := f.device(remote).FindReporting(target); !known.Off() {
		t.Errorf("still on: %+v", known)
	}
}

func TestBindings(t *testing.T) {
	f := startWithRemote(t)
	has := func(b tasmota.Binding) bool { return slices.Contains(f.device(remote).Bindings.List, b) }
	toLamp := tasmota.Binding{Endpoint: 1, Cluster: 8, ToDevice: lamp, ToEndpoint: 15}
	if got := f.run(t, remote, f.Bind(remote, toLamp)); got.Phase != state.Idle || !has(toLamp) || len(f.device(remote).Bindings.List) != 4 {
		t.Errorf("bind: %+v, %+v", got, f.device(remote).Bindings)
	}
	if got := f.run(t, remote, f.Unbind(remote, toLamp)); got.Phase != state.Idle || has(toLamp) {
		t.Errorf("unbind: %+v, %+v", got, f.device(remote).Bindings)
	}
	if got := f.run(t, remote, f.Unbind(remote, toLamp)); got.Phase != state.Failed || !strings.Contains(got.Error, "does not have this binding") {
		t.Errorf("unbind twice: %+v", got)
	}
	toBridge := tasmota.Binding{Endpoint: 1, Cluster: 8, ToEndpoint: 1}
	stored := toBridge
	stored.ToDevice = simbridge.Coordinator
	if got := f.run(t, remote, f.Bind(remote, toBridge)); got.Phase != state.Idle || !has(stored) {
		t.Errorf("bridge: %+v, %+v", got, f.device(remote).Bindings)
	}
	for name, b := range map[string]tasmota.Binding{
		"itself":         {Endpoint: 1, Cluster: 6, ToDevice: remote, ToEndpoint: 1},
		"unknown target": {Endpoint: 1, Cluster: 6, ToDevice: "0x0000000000000009", ToEndpoint: 1},
		"wrong cluster":  {Endpoint: 1, Cluster: 0x0402, ToDevice: lamp, ToEndpoint: 15},
		"no target":      {Endpoint: 1, Cluster: 6},
		"group":          {Endpoint: 1, Cluster: 6, ToGroup: 0xFFFF},
	} {
		if err := f.Bind(remote, b); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestNoBindingTable(t *testing.T) {
	f := startWith(t, nil, func(b *simbridge.Bridge, _ *Timeouts) {
		b.Join(simbridge.Device{Short: "0x0004", IEEE: remote, NoBindingTable: true})
	})
	f.eventually(t, "remote", func() bool { return f.device(remote).Complete() })
	if got := f.run(t, remote, f.ReadBindings(remote)); got.Phase != state.Idle || f.device(remote).Bindings == nil || !f.device(remote).Bindings.Unsupported {
		t.Errorf("%+v, %+v", got, f.device(remote).Bindings)
	}
}
