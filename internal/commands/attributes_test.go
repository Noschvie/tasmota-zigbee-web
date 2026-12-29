// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package commands

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/simbridge"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

const device = "0x0000000000000003"

// startWithAttributes adds a device with attributes that it does not report by
// itself.
func startWithAttributes(t *testing.T) fixture {
	t.Helper()
	f := startWith(t, nil, func(b *simbridge.Bridge, _ *Timeouts) {
		b.Join(simbridge.Device{Short: "0x0003", IEEE: device, Endpoints: []simbridge.Endpoint{{ID: 2, Input: []string{"0x0008"}}},
			Attributes: map[string]simbridge.Attribute{
				"0008/0011": {Name: "OnLevel", Value: 254.0},
				"0008/0010": {Name: "OnOffTransitionTime", Value: 10.0, Divider: 10, ReadOnly: true},
				"FC00/0001": {Name: "FC00/0001", Value: 1.0},
			}})
	})
	f.eventually(t, "device", func() bool { d := f.device(device); return d.Complete() && len(d.Endpoints) > 0 })
	return f
}

func (f fixture) value(name string) string {
	d := f.device(device)
	i := slices.IndexFunc(d.Values, func(v state.Value) bool { return v.Name == name && v.Endpoint == 2 })
	if i < 0 {
		return ""
	}
	return d.Values[i].Text
}

func TestReadAttribute(t *testing.T) {
	f := startWithAttributes(t)
	if got := f.run(t, device, f.ReadAttribute(device, tasmota.Target{Endpoint: 2, Cluster: 8, ID: 0x11})); got.Phase != state.Idle || f.value("OnLevel") != "254" {
		t.Errorf("%+v, value %q", got, f.value("OnLevel"))
	}
	// Nobody tells that a device does not have an attribute.
	if got := f.run(t, device, f.ReadAttribute(device, tasmota.Target{Endpoint: 2, Cluster: 8, ID: 0x12})); got.Phase != state.Failed || !strings.Contains(got.Error, "did not report") {
		t.Errorf("unsupported: %+v", got)
	}
	if err := f.ReadAttribute(device, tasmota.Target{Endpoint: 1, Cluster: 0x21}); !errors.Is(err, ErrInvalid) {
		t.Errorf("security keys: %v", err)
	}
}

func TestWriteAttribute(t *testing.T) {
	f := startWithAttributes(t)
	write := func(cluster, id, dataType int, value string) state.CommandStatus {
		t.Helper()
		w, err := tasmota.NewWrite(tasmota.Target{Endpoint: 2, Cluster: cluster, ID: id}, dataType, value)
		if err != nil {
			t.Fatal(err)
		}
		return f.run(t, device, f.WriteAttribute(device, w))
	}
	if got := write(8, 0x11, 0, "100"); got.Phase != state.Idle || f.value("OnLevel") != "100" {
		t.Errorf("%+v, value %q", got, f.value("OnLevel"))
	}
	if got := write(0xFC00, 1, 0x20, "7"); got.Phase != state.Idle || f.value("FC00/0001") != "7" {
		t.Errorf("unknown attribute: %+v, value %q", got, f.value("FC00/0001"))
	}
	if got := write(8, 0x10, 0, "2"); got.Phase != state.Failed || !strings.Contains(got.Error, "refused the command: READ_ONLY") {
		t.Errorf("refused: %+v", got)
	}
}

func TestRemove(t *testing.T) {
	f := startWith(t, nil, func(_ *simbridge.Bridge, timeouts *Timeouts) { timeouts.Leave = 10 * time.Millisecond })
	f.eventually(t, "clusters", func() bool { return len(f.device(lamp).Endpoints) > 0 })
	// The bridge accepts it for a silent device as well.
	for id, short := range map[string]string{lamp: "0xE1A7", quiet: "0x0002"} {
		if err := f.Remove(id); err != nil {
			t.Fatal(err)
		}
		f.eventually(t, "removal", func() bool { _, _, ok := f.store.Device(id); return !ok })
		sent := f.bridge.Commands()
		leave, forget := slices.Index(sent, "ZbLeave "+short), slices.Index(sent, "ZbForget "+short)
		if leave < 0 || forget < leave {
			t.Errorf("commands = %v", sent)
		}
		if err := f.Remove(id); !errors.Is(err, ErrUnknownDevice) {
			t.Errorf("again: %v", err)
		}
	}
}

func TestRemoveWithoutAnswer(t *testing.T) {
	f := startWith(t, nil, func(_ *simbridge.Bridge, timeouts *Timeouts) { timeouts.Query = 300 * time.Millisecond })
	f.bridge.SetMute(true)
	if got := f.run(t, lamp, f.Remove(lamp)); got.Error != "No answer from the bridge." || f.sent("ZbForget") != 0 {
		t.Errorf("%+v, %v", got, f.bridge.Commands())
	}
}
