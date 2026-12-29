// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package live

import (
	"errors"
	"slices"
	"testing"

	"github.com/noschvie/tasmota-zigbee-web/internal/state"
)

func TestChangesAddUp(t *testing.T) {
	hub := NewHub()
	sub, err := hub.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	hub.Publish(state.Change{Devices: []string{"a"}})
	hub.Publish(state.Change{Devices: []string{"b", "a"}})
	hub.Publish(state.Change{Bridge: true})
	<-sub.Wake
	if c := sub.Take(); !c.Bridge || !slices.Equal(c.Devices, []string{"a", "b"}) {
		t.Errorf("change = %+v", c)
	}
	if c := sub.Take(); c.Bridge || c.Devices != nil {
		t.Errorf("second take = %+v", c)
	}
	hub.Close()
	if _, open := <-sub.Wake; open {
		t.Error("subscription still open")
	}
	hub.Publish(state.Change{Bridge: true})
	sub.Unsubscribe()
	if _, err := hub.Subscribe(); !errors.Is(err, ErrClosed) {
		t.Errorf("error = %v", err)
	}
}

func TestLimit(t *testing.T) {
	hub := NewHub()
	for range MaxSubscriptions {
		if _, err := hub.Subscribe(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := hub.Subscribe(); !errors.Is(err, ErrTooMany) {
		t.Errorf("error = %v", err)
	}
}
