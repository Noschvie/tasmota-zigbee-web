// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/commands"
	"github.com/noschvie/tasmota-zigbee-web/internal/live"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

const lamp = "0x000D6F00AABBCCDD"

type fakeCommands struct {
	err   error
	calls []string
	stats commands.Stats
}

func (f *fakeCommands) Power(id string, power tasmota.Power) error {
	f.calls = append(f.calls, id+" "+string(power))
	return f.err
}

func (f *fakeCommands) Dimmer(id string, percent int) error {
	f.calls = append(f.calls, fmt.Sprint(id, " dimmer ", percent))
	return f.err
}

func (f *fakeCommands) ColorTemperature(id string, mired int) error {
	f.calls = append(f.calls, fmt.Sprint(id, " ct ", mired))
	return f.err
}

func (f *fakeCommands) Rename(id, name string) error {
	f.calls = append(f.calls, id+" name "+name)
	return f.err
}

func (f *fakeCommands) RefreshDevice(id string) error {
	f.calls = append(f.calls, id+" refresh")
	return f.err
}

func (f *fakeCommands) Probe(id string) error {
	f.calls = append(f.calls, id+" probe")
	return f.err
}

func (f *fakeCommands) SetLight(id string, light int) error {
	f.calls = append(f.calls, fmt.Sprint(id, " light ", light))
	return f.err
}

func (f *fakeCommands) ReadAttribute(id string, target tasmota.Target) error {
	f.calls = append(f.calls, fmt.Sprint(id, " read ", target))
	return f.err
}

func (f *fakeCommands) WriteAttribute(id string, write tasmota.Write) error {
	f.calls = append(f.calls, id+" "+write.Command("0xE1A7").Payload)
	return f.err
}

func (f *fakeCommands) ReadReporting(id string) error {
	f.calls = append(f.calls, id+" read reporting")
	return f.err
}

func (f *fakeCommands) SetReporting(id string, r tasmota.Reporting) error {
	f.calls = append(f.calls, id+" "+r.Command("0xE1A7").Payload)
	return f.err
}

func (f *fakeCommands) ReadBindings(id string) error {
	f.calls = append(f.calls, id+" read bindings")
	return f.err
}

func (f *fakeCommands) Bind(id string, b tasmota.Binding) error {
	f.calls = append(f.calls, fmt.Sprintf("%s bind %+v", id, b))
	return f.err
}

func (f *fakeCommands) Unbind(id string, b tasmota.Binding) error {
	f.calls = append(f.calls, fmt.Sprintf("%s unbind %+v", id, b))
	return f.err
}

func (f *fakeCommands) Remove(id string) error {
	f.calls = append(f.calls, id+" remove")
	return f.err
}

func (f *fakeCommands) CreateGroup(id int, name string) error {
	f.calls = append(f.calls, fmt.Sprint("create ", id, " ", name))
	return f.err
}

func (f *fakeCommands) RenameGroup(id int, name string) error {
	f.calls = append(f.calls, fmt.Sprint("group ", id, " name ", name))
	return f.err
}

func (f *fakeCommands) RemoveGroup(id int) error {
	f.calls = append(f.calls, fmt.Sprint("group ", id, " remove"))
	return f.err
}

func (f *fakeCommands) GroupPower(id int, power tasmota.Power) error {
	f.calls = append(f.calls, fmt.Sprint("group ", id, " ", power))
	return f.err
}

func (f *fakeCommands) GroupDimmer(id, percent int) error {
	f.calls = append(f.calls, fmt.Sprint("group ", id, " dimmer ", percent))
	return f.err
}

func (f *fakeCommands) GroupColorTemperature(id, mired int) error {
	f.calls = append(f.calls, fmt.Sprint("group ", id, " ct ", mired))
	return f.err
}

func (f *fakeCommands) AddMembers(id int, devices []string) error {
	f.calls = append(f.calls, fmt.Sprint("group ", id, " add ", devices))
	return f.err
}

func (f *fakeCommands) RemoveMember(id int, device string) error {
	f.calls = append(f.calls, fmt.Sprint("group ", id, " drop ", device))
	return f.err
}

func (f *fakeCommands) StoreScene(id, scene int, name string) error {
	f.calls = append(f.calls, fmt.Sprint("group ", id, " store ", scene, " ", name))
	return f.err
}

func (f *fakeCommands) RenameScene(id, scene int, name string) error {
	f.calls = append(f.calls, fmt.Sprint("group ", id, " scene ", scene, " name ", name))
	return f.err
}

func (f *fakeCommands) RecallScene(id, scene int) error {
	f.calls = append(f.calls, fmt.Sprint("group ", id, " recall ", scene))
	return f.err
}

func (f *fakeCommands) RemoveScene(id, scene int) error {
	f.calls = append(f.calls, fmt.Sprint("group ", id, " remove scene ", scene))
	return f.err
}

func (f *fakeCommands) ReadGroups() error {
	f.calls = append(f.calls, fmt.Sprint("read groups"))
	return f.err
}

func (f *fakeCommands) ReadMap() error {
	f.calls = append(f.calls, "read map")
	return f.err
}

func (f *fakeCommands) PermitJoin(open bool) error {
	f.calls = append(f.calls, fmt.Sprint("join ", open))
	return f.err
}

func (f *fakeCommands) Refresh() error {
	f.calls = append(f.calls, "refresh")
	return f.err
}

func (f *fakeCommands) Stats() commands.Stats { return f.stats }

func ptr[T any](v T) *T { return &v }

func setup(t *testing.T, basePath string) (http.Handler, *state.Store, *fakeCommands, *live.Hub) {
	t.Helper()
	hub := live.NewHub()
	store := state.New("bridge", nil, nil, hub.Publish)
	store.UpdateBridge(func(b *state.Bridge) { b.BrokerConnected, b.Presence, b.Ready = true, state.Online, true })
	store.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", IEEEAddress: lamp, Name: `<b>Lamp</b>`, Power: ptr(true)})
	fake := &fakeCommands{}
	return NewHandler(Dependencies{Bridges: []Bridge{{State: store, Commands: fake, Live: hub}}, BasePath: basePath, Version: "test",
		Logger: slog.New(slog.DiscardHandler)}), store, fake, hub
}

func get(handler http.Handler, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w
}

func token(t *testing.T, page string) string {
	t.Helper()
	m := regexp.MustCompile(`data-csrf="([^"]+)"`).FindStringSubmatch(page)
	if m == nil {
		t.Fatal("no CSRF token on the page")
	}
	return m[1]
}

func post(handler http.Handler, path string, form url.Values) *httptest.ResponseRecorder {
	return postFrom(handler, "", path, form)
}

// postFrom posts like htmx from a page where target is replaced by the answer.
func postFrom(handler http.Handler, target, path string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("HX-Target", target)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func TestDevicesPage(t *testing.T) {
	handler, _, _, _ := setup(t, "/zigbee")
	w := get(handler, "/zigbee/")
	body := w.Body.String()
	for _, want := range []string{
		"&lt;b&gt;Lamp&lt;/b&gt;", "No sign-in", `data-events="/zigbee/events?page=devices"`,
		`hx-post="/zigbee/devices/` + lamp + `/power"`, `value="on" aria-pressed="true"`, `value="off" aria-pressed="false"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %s", want)
		}
	}
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") {
		t.Errorf("CSP = %s", csp)
	}
	if code := get(handler, "/").Code; code != http.StatusNotFound {
		t.Errorf("outside the base path: %d", code)
	}
	if code := get(handler, "/healthz").Code; code != http.StatusOK {
		t.Errorf("healthz: %d", code)
	}
}

func TestOfflineLocksButtons(t *testing.T) {
	handler, store, _, _ := setup(t, "")
	store.UpdateBridge(func(b *state.Bridge) { b.Presence = state.Offline })
	body := get(handler, "/").Body.String()
	if !strings.Contains(body, "The Zigbee bridge is offline") || strings.Count(body, `aria-pressed="false" disabled`)+strings.Count(body, `aria-pressed="true" disabled`) != 2 {
		t.Errorf("offline page: %s", body)
	}
}

func TestPower(t *testing.T) {
	handler, _, fake, _ := setup(t, "")
	csrf := token(t, get(handler, "/").Body.String())
	path := "/devices/" + lamp + "/power"
	for name, test := range map[string]struct {
		path, csrf, power string
		err               error
		status, calls     int
		text              string
	}{
		"accepted":       {path, csrf, "on", nil, 202, 1, `id="device-` + lamp},
		"no token":       {path, "", "on", nil, 403, 0, "out of date"},
		"wrong token":    {path, "x", "on", nil, 403, 0, "out of date"},
		"invalid value":  {path, csrf, "on;Restart 1", nil, 400, 0, "Invalid value"},
		"invalid device": {"/devices/0xE1A7/power", csrf, "on", nil, 400, 0, "no longer known"},
		"unknown device": {"/devices/0x0000000000000001/power", csrf, "on", commands.ErrUnknownDevice, 404, 1, "no longer known"},
		"offline":        {path, csrf, "off", commands.ErrUnavailable, 503, 1, "not available"},
		"busy":           {path, csrf, "off", commands.ErrBusy, 409, 1, "data-revision"},
		"queue full":     {path, csrf, "off", commands.ErrQueueFull, 503, 1, "data-revision"},
	} {
		t.Run(name, func(t *testing.T) {
			fake.calls, fake.err = nil, test.err
			w := post(handler, test.path, url.Values{"csrf_token": {test.csrf}, "power": {test.power}})
			if w.Code != test.status || len(fake.calls) != test.calls || !strings.Contains(w.Body.String(), test.text) {
				t.Errorf("status %d, calls %v, body %s", w.Code, fake.calls, w.Body)
			}
		})
	}
	if code := get(handler, path).Code; code == http.StatusOK {
		t.Error("GET switches a device")
	}
}

// Every page gets the name and address of the bridge: in an event of its own,
// or in the region if its heading is part of that.
func TestEventsNameBridge(t *testing.T) {
	handler, store, _, _ := setup(t, "")
	store.UpdateBridge(func(b *state.Bridge) { b.Network.Hostname = "tasmota-hall" })
	for query, want := range map[string]string{
		"page=devices": "bridge-line", "page=map": "bridge-line", "page=pairing": "bridge-line", "page=service": "bridge-line",
		"page=device&device=" + lamp: "snapshot", "page=groups": "snapshot", "page=group&group=7": "snapshot",
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequestWithContext(ctx, "GET", "/events?"+query, nil))
		cancel()
		var found []string
		for event := range strings.SplitSeq(recorder.Body.String(), "\n\n") {
			if strings.Contains(event, "tasmota-hall") {
				name, _, _ := strings.Cut(strings.TrimPrefix(event, "event: "), "\n")
				found = append(found, name)
			}
		}
		if len(found) != 1 || found[0] != want {
			t.Errorf("%s: bridge named in %v, want %s", query, found, want)
		}
	}
}

// Two browsers get a snapshot first and then every change.
func TestEvents(t *testing.T) {
	handler, store, _, hub := setup(t, "")
	server := httptest.NewServer(handler)
	defer server.Close()

	var streams []*bufio.Scanner
	for range 2 {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		request, _ := http.NewRequestWithContext(ctx, "GET", server.URL+"/events?page=devices", nil)
		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		scanner := bufio.NewScanner(response.Body)
		scanner.Buffer(nil, 1<<20)
		streams = append(streams, scanner)
	}
	// next returns the name and data of the next event.
	next := func(s *bufio.Scanner) (name, data string) {
		for s.Scan() {
			line := s.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				name = line[7:]
			case strings.HasPrefix(line, "data: "):
				data += line[6:]
			case line == "" && name != "":
				return name, data
			}
		}
		return "", ""
	}
	expect := func(want, text string) {
		t.Helper()
		for i, stream := range streams {
			if name, data := next(stream); name != want || !strings.Contains(data, text) {
				t.Fatalf("browser %d: event %s %s, want %s with %s", i, name, data, want, text)
			}
		}
	}
	expect("bridge", "online")
	expect("bridge-line", "bridge")
	expect("snapshot", lamp)
	store.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Power: ptr(false)})
	expect("device", `value="off" aria-pressed="true"`)
	store.SetDeviceList([]tasmota.DeviceRef{})
	expect("device-removed", "device-"+lamp)
	store.UpdateBridge(func(b *state.Bridge) { b.Presence = state.Offline })
	expect("bridge", "offline")
	expect("bridge-line", "bridge")
	expect("snapshot", "bridge is offline")
	hub.Close()
	expect("", "")
}
