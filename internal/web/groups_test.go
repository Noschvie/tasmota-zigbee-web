// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bufio"
	"fmt"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/noschvie/tasmota-zigbee-web/internal/commands"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

const shelf = "0x0000000000000002"

// withGroup adds a second lamp, a sensor and the group 100 with both lamps.
func withGroup(store *state.Store) {
	store.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Dimmer: ptr(127)})
	store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", IEEEAddress: shelf, Name: "Shelf", Power: ptr(false), Dimmer: ptr(254)})
	store.Report(tasmota.DeviceReport{ShortAddress: "0x0003", IEEEAddress: "0x0000000000000003", Name: "Sensor",
		Values: []tasmota.Value{{Endpoint: 1, Name: "BatteryPercentage", Text: "80"}}})
	store.CreateGroup(100, "<i>Room</i>")
	for _, short := range []string{"0xE1A7", "0x0002"} {
		store.ApplyGroupAnswer(tasmota.GroupAnswer{ShortAddress: short, Kind: tasmota.GroupAdded, Group: 100})
	}
	store.ApplyGroupAnswer(tasmota.GroupAnswer{ShortAddress: "0x0002", Kind: tasmota.SceneStored, Group: 100, Scene: 1})
}

func TestGroupPages(t *testing.T) {
	handler, store, _, _ := setup(t, "/zigbee")
	contains(t, get(handler, "/zigbee/groups").Body.String(), "No groups known yet", `data-events="/zigbee/events?page=groups"`)
	withGroup(store)

	contains(t, get(handler, "/zigbee/groups").Body.String(), `href="/zigbee/groups/100"`, "&lt;i&gt;Room&lt;/i&gt;", "&lt;b&gt;Lamp&lt;/b&gt;, Shelf",
		`hx-post="/zigbee/groups/100/power?list"`, "1 of 2 are on")
	body := get(handler, "/zigbee/groups/100").Body.String()
	contains(t, body, "50 to 100 %", "1 of 2 devices, not in &lt;b&gt;Lamp&lt;/b&gt;", "Scene 1", "Off · 100 %",
		`hx-post="/zigbee/groups/100/dimmer"`, `data-events="/zigbee/events?group=100&amp;page=group"`)
	lacks(t, body, "/color-temperature", `aria-pressed="true" disabled`)

	// The same values, and a device without power that does not count.
	store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", Power: ptr(true), Dimmer: ptr(128)})
	body = get(handler, "/zigbee/groups/100").Body.String()
	contains(t, body, `value="on" aria-pressed="true"`, "50 %")
	lacks(t, body, " are on", "50 to")
	store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", Power: ptr(false), Reachable: ptr(false)})
	lacks(t, get(handler, "/zigbee/groups/100").Body.String(), " are on")

	contains(t, get(handler, "/zigbee/devices/"+shelf).Body.String(), `href="/zigbee/groups/100"`)
	store.SetDeviceList([]tasmota.DeviceRef{{ShortAddress: "0xE1A7"}})
	contains(t, get(handler, "/zigbee/groups/100").Body.String(), "Not known to the bridge")

	for path, status := range map[string]int{"/groups/5": 404, "/groups/0": 404, "/groups/x": 404, "/groups/70000": 404} {
		if w := get(handler, "/zigbee"+path); w.Code != status {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
}

func TestGroupDialogs(t *testing.T) {
	handler, store, _, _ := setup(t, "")
	withGroup(store)
	contains(t, get(handler, "/groups/new").Body.String(), `value="101"`)
	store.RemoveMember(100, shelf)
	body := get(handler, "/groups/100/members").Body.String()
	contains(t, body, shelf)
	lacks(t, body, lamp, "Sensor")
	store.SetClusters(tasmota.ClusterReport{ShortAddress: "0x0002", Endpoint: 1, Input: []string{"0x0006"}}) // no groups
	contains(t, get(handler, "/groups/100/members").Body.String(), "no other device")
	if w := get(handler, "/groups/5/members"); w.Code != 404 {
		t.Errorf("unknown group: %d", w.Code)
	}
}

func TestGroupActions(t *testing.T) {
	handler, store, fake, _ := setup(t, "/zigbee")
	withGroup(store)
	store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", CT: ptr(300)}) // for the control that shows the error
	csrf := token(t, get(handler, "/zigbee/groups/100").Body.String())
	for _, test := range []struct {
		path, form, call string
	}{
		{"/groups/read", "", "read groups"},
		{"/groups/100/power", "power=on", "group 100 on"},
		{"/groups/100/dimmer", "value=40", "group 100 dimmer 40"},
		{"/groups/100/color-temperature", "value=300", "group 100 ct 300"},
		{"/groups/100/name", "name=+Kitchen+", "group 100 name Kitchen"},
		{"/groups/100/members", "device=a&device=b", "group 100 add [a b]"},
		{"/groups/100/members/remove", "device=a", "group 100 drop a"},
		{"/groups/100/scenes", "name=Evening", "group 100 store 0 Evening"},
		{"/groups/100/scenes/store", "scene=1", "group 100 store 1 "},
		{"/groups/100/scenes/recall", "scene=1", "group 100 recall 1"},
		{"/groups/100/scenes/name", "scene=1&name=Night", "group 100 scene 1 name Night"},
		{"/groups/100/scenes/remove", "scene=1", "group 100 remove scene 1"},
		{"/groups/100/remove", "", "group 100 remove"},
	} {
		fake.calls, fake.err = nil, nil
		form, err := url.ParseQuery(test.form)
		if err != nil {
			t.Fatal(err)
		}
		if w := post(handler, "/zigbee"+test.path, form); w.Code != 403 || len(fake.calls) != 0 {
			t.Errorf("%s without token: %d, %v", test.path, w.Code, fake.calls)
		}
		form.Set("csrf_token", csrf)
		w := post(handler, "/zigbee"+test.path, form)
		if w.Code != 202 || !slices.Equal(fake.calls, []string{test.call}) || !strings.Contains(w.Body.String(), `id="live"`) {
			t.Errorf("%s: %d, %q", test.path, w.Code, fake.calls)
		}
		fake.err = fmt.Errorf("%w: something is wrong", commands.ErrInvalid)
		if test.call == "read groups" {
			continue
		}
		if w = post(handler, "/zigbee"+test.path, form); w.Code != 400 || !strings.Contains(w.Body.String(), "Something is wrong.") {
			t.Errorf("%s refused: %d %s", test.path, w.Code, w.Body)
		}
		// Every dialog that is named in an answer exists.
		if target := w.Header().Get("HX-Retarget"); target != "" {
			contains(t, get(handler, "/zigbee/groups/100").Body.String(), `id="`+target[1:]+`"`, `id="`+strings.TrimSuffix(target[1:], "-error")+`-dialog"`)
		}
	}

	fake.err = commands.ErrBusy
	form := url.Values{"csrf_token": {csrf}, "power": {"on"}}
	contains(t, post(handler, "/zigbee/groups/100/power?list", form).Body.String(), "Another command is still running.", "<h1>Groups</h1>")

	fake.calls, fake.err = nil, nil
	form = url.Values{"csrf_token": {csrf}, "number": {"7"}, "name": {"New"}}
	w := post(handler, "/zigbee/groups", form)
	if w.Code != 201 || w.Header().Get("HX-Redirect") != "/zigbee/groups/7" || !slices.Equal(fake.calls, []string{"create 7 New"}) {
		t.Errorf("create: %d, %v, %v", w.Code, w.Header(), fake.calls)
	}
	fake.err = fmt.Errorf("%w: the name must not be empty", commands.ErrInvalid)
	if w = post(handler, "/zigbee/groups", form); w.Code != 400 || w.Header().Get("HX-Retarget") != "#create-group-error" {
		t.Errorf("create refused: %d, %v", w.Code, w.Header())
	}
}

// The page of a group follows its devices and the groups.
func TestGroupEvents(t *testing.T) {
	handler, store, _, hub := setup(t, "")
	withGroup(store)
	server := httptest.NewServer(handler)
	defer server.Close()
	defer hub.Close()
	response, err := server.Client().Get(server.URL + "/events?page=group&group=100")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	lines := bufio.NewScanner(response.Body)
	until := func(text string) {
		t.Helper()
		for lines.Scan() {
			if strings.Contains(lines.Text(), text) {
				return
			}
		}
		t.Fatalf("no %q", text)
	}
	until("1 of 2 are on")
	store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", Dimmer: ptr(25)})
	until("10 to 50 %")
	store.RenameGroup(100, "Kitchen")
	until(`data-title="Kitchen"`)
	store.DeleteGroup(100)
	until("Unknown group")
}

// A lamp whose type has no color temperature does not bring it to its group.
func TestLampTypeInGroups(t *testing.T) {
	converter := state.Device{Dimmer: ptr(30), CT: ptr(300)}
	if level, ct := groupSliders([]state.Device{converter}); level == nil || ct == nil {
		t.Errorf("without a type: %v, %v", level, ct)
	}
	converter.Light = ptr(state.LightDimmable)
	if level, ct := groupSliders([]state.Device{converter}); level == nil || ct != nil {
		t.Errorf("dimmable: %v, %v", level, ct)
	}
}
