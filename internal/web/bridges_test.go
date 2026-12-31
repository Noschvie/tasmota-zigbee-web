// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bufio"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/live"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// twoBridges are a bridge with a lamp and one that is offline, below /zigbee.
// The second name needs escaping.
func twoBridges(t *testing.T) (http.Handler, []*fakeCommands, []*state.Store) {
	t.Helper()
	deps := Dependencies{BasePath: "/zigbee", Version: "test", Logger: slog.New(slog.DiscardHandler)}
	var fakes []*fakeCommands
	var stores []*state.Store
	for i, name := range []string{"hall", "garage?ä"} {
		hub := live.NewHub()
		store := state.New(name, nil, nil, hub.Publish)
		store.UpdateBridge(func(b *state.Bridge) {
			b.BrokerConnected, b.Presence, b.Ready = true, []state.Presence{state.Online, state.Offline}[i], i == 0
		})
		store.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", IEEEAddress: lamp, Name: "Lamp " + name, Power: ptr(true)})
		fakes, stores = append(fakes, &fakeCommands{}), append(stores, store)
		deps.Bridges = append(deps.Bridges, Bridge{Name: name, State: store, Commands: fakes[i], Live: hub})
	}
	return NewHandler(deps), fakes, stores
}

func TestSeveralBridges(t *testing.T) {
	handler, fakes, stores := twoBridges(t)
	const garage = "/zigbee/bridges/garage%3F%C3%A4"

	for path, want := range map[string]string{
		"/zigbee/":                    "/zigbee/bridges/hall/",
		"/zigbee" + lampPath + "?a=b": "/zigbee/bridges/hall" + lampPath + "?a=b", // bookmarks
		garage:                        garage + "/",
	} {
		if w := get(handler, path); w.Code != http.StatusFound || w.Header().Get("Location") != want {
			t.Errorf("%s: %d %s", path, w.Code, w.Header().Get("Location"))
		}
	}
	for _, path := range []string{"/zigbee/bridges/other/", "/zigbee/bridges/other", garage + "/nothing"} {
		w := get(handler, path)
		if w.Code == http.StatusFound {
			w = get(handler, w.Header().Get("Location"))
		}
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", path, w.Code)
		}
	}

	page := get(handler, "/zigbee/bridges/hall/groups").Body.String()
	contains(t, page, `href="/zigbee/bridges/hall/map"`, `href="`+garage+`/groups"`, "offline", `src="/zigbee/static/app.js?`,
		`data-events="/zigbee/bridges/hall/events?page=groups"`, `data-session="/zigbee/auth/session"`)
	page = get(handler, garage+"/").Body.String()
	contains(t, page, "Lamp garage?ä", `hx-post="`+garage+lampPath+`/power"`)
	lacks(t, page, `/bridges/hall`+lampPath+`/power`) // only a link in the tree
	contains(t, page, `href="/zigbee/bridges/hall`+lampPath+`"`)
	page = get(handler, garage+lampPath).Body.String()
	if strings.Count(page, `aria-current="page"`) < 3 { // the page in the navigation, the device in both trees
		t.Error("the device is not marked in the tree")
	}

	form := url.Values{"csrf_token": {token(t, page)}, "power": {"off"}}
	if w := post(handler, garage+lampPath+"/power", form); w.Code != http.StatusAccepted {
		t.Errorf("status %d", w.Code)
	}
	if len(fakes[0].calls) != 0 || strings.Join(fakes[1].calls, ",") != lamp+" OFF" && strings.Join(fakes[1].calls, ",") != lamp+" off" {
		t.Errorf("calls = %v, %v", fakes[0].calls, fakes[1].calls)
	}

	// The device names of the bridges replace the topics, unless they are the same.
	for _, store := range stores {
		store.UpdateBridge(func(b *state.Bridge) { b.DeviceName = "Bridge" })
	}
	contains(t, get(handler, garage+"/").Body.String(), "Bridge (hall)", "Bridge (garage?ä)")
}

// The stream carries the rows of its own bridge, and the tree of all.
func TestStreamOfABridge(t *testing.T) {
	handler, _, stores := twoBridges(t)
	server := httptest.NewServer(handler)
	defer server.Close()
	response, err := server.Client().Get(server.URL + "/zigbee/bridges/hall/events?page=devices")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	timeout := time.AfterFunc(5*time.Second, func() { response.Body.Close() })
	defer timeout.Stop()
	var seen strings.Builder
	lines := bufio.NewScanner(response.Body)
	until := func(text string) {
		t.Helper()
		for lines.Scan() {
			seen.WriteString(lines.Text() + "\n")
			if strings.Contains(lines.Text(), text) {
				return
			}
		}
		t.Fatalf("stream without %q: %s", text, seen.String())
	}
	until("event: bridges")
	until("event: snapshot")
	rest := seen.Len()
	stores[1].Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Power: ptr(false)})
	stores[1].UpdateBridge(func(b *state.Bridge) { b.Presence, b.Ready = state.Online, true })
	stores[0].Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Power: ptr(false)})
	until("event: device")
	if strings.Contains(seen.String()[rest:], "event: device\n") && strings.Count(seen.String()[rest:], "event: device\n") != 1 {
		t.Error("the stream has rows of the other bridge")
	}
	stores[1].Rename(tasmota.DeviceRef{ShortAddress: "0xE1A7", Name: "Door light"})
	until("Door light") // only in the tree
	stores[1].UpdateBridge(func(b *state.Bridge) { b.DeviceName = "Workshop" })
	until("Workshop")
}

func TestOneBridgeHasNoTree(t *testing.T) {
	handler, _, _, _ := setup(t, "")
	page := get(handler, "/").Body.String()
	lacks(t, page, "data-bridge-tree", "data-bridge-current", "/bridges/")
}
