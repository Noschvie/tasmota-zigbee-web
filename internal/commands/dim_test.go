// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package commands

import (
	"errors"
	"testing"
	"time"
)

func TestDim(t *testing.T) {
	f := start(t)
	f.eventually(t, "power", func() bool { return f.device(lamp).Power != nil })
	if err := f.Dim(lamp, true, 100); err != nil { // the lamp is off
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if err := f.DimStop(lamp); err != nil {
		t.Fatal(err)
	}
	const read = `ZbSend {"Device":"0xE1A7","Read":{"Dimmer":true}}`
	before := f.sent(read)
	f.eventually(t, "stopped brightness", func() bool {
		d := f.device(lamp)
		return f.sent(read) > before && *d.Power && *d.Dimmer > 5 && *d.Dimmer < 120
	})
	level := *f.device(lamp).Dimmer

	if err := f.Dim(lamp, true, 12); err != nil { // ends without a stop
		t.Fatal(err)
	}
	f.eventually(t, "step", func() bool { return *f.device(lamp).Dimmer == level+30 })
}

// A stop is on time even if the queue waits for another device.
func TestDimDoesNotWait(t *testing.T) {
	f := startWith(t, nil, nil)
	f.timeouts.Send = 5 * time.Second
	if err := f.Power(quiet, "on"); err != nil {
		t.Fatal(err)
	}
	f.eventually(t, "running command", func() bool { return f.Stats().Running == "ZbSend" })
	if err := errors.Join(f.Dim(lamp, false, 100), f.DimStop(lamp)); err != nil {
		t.Fatal(err)
	}
	f.eventually(t, "stop", func() bool { return f.sent(`ZbSend {"Device":"0xE1A7","Send":{"DimmerStop":true}}`) == 1 })
	if f.Stats().Running != "ZbSend" {
		t.Error("the other command has ended")
	}
}

func TestDimFails(t *testing.T) {
	f := start(t)
	if err := f.Dim(lamp, true, 0); !errors.Is(err, ErrInvalid) {
		t.Error(err)
	}
	if err := f.DimStop("0x0000000000000009"); !errors.Is(err, ErrUnknownDevice) {
		t.Error(err)
	}
	f.bridge.SetOnline(false)
	f.eventually(t, "offline", func() bool { return !f.store.Bridge().Controllable() })
	if err := f.Dim(lamp, true, 100); !errors.Is(err, ErrUnavailable) {
		t.Error(err)
	}
}
