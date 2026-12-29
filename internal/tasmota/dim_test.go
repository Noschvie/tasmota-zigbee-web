// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package tasmota

import (
	"testing"
	"time"
)

func TestDim(t *testing.T) {
	lamp := ToDevice("0xE1A7", 0)
	for _, test := range []struct {
		up       bool
		percent  int
		want     string
		duration time.Duration
	}{
		{true, 100, "0008!05/0032", 5080 * time.Millisecond},
		{false, 100, "0008!01/0132", 5080 * time.Millisecond},
		{true, 50, "0008!06/007F1900", 2500 * time.Millisecond},
		{false, 12, "0008!02/011E0600", 600 * time.Millisecond},
		{true, 1, "0008!06/00030100", 100 * time.Millisecond},
	} {
		command, duration := lamp.Dim(test.up, test.percent)
		if want := `{"Device":"0xE1A7","Send":"` + test.want + `"}`; command.Payload != want || duration != test.duration {
			t.Errorf("up %v, %d %%: %s, %v; want %s, %v", test.up, test.percent, command.Payload, duration, want, test.duration)
		}
	}
	if got := lamp.DimStop().Payload; got != `{"Device":"0xE1A7","Send":{"DimmerStop":true}}` {
		t.Error(got)
	}
}
