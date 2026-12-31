// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bufio"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/commands"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

const lampPath = "/devices/" + lamp

func contains(t *testing.T, body string, want ...string) {
	t.Helper()
	for _, text := range want {
		if !strings.Contains(body, text) {
			t.Errorf("lacks %s", text)
		}
	}
}

func lacks(t *testing.T, body string, unwanted ...string) {
	t.Helper()
	for _, text := range unwanted {
		if strings.Contains(body, text) {
			t.Errorf("has %s", text)
		}
	}
}

func TestDevicePage(t *testing.T) {
	handler, store, _, _ := setup(t, "/zigbee")
	body := get(handler, "/zigbee"+lampPath).Body.String()
	contains(t, body, "&lt;b&gt;Lamp&lt;/b&gt;", `data-events="/zigbee/events?device=`+lamp+`&amp;page=device"`, "No endpoints known yet")
	lacks(t, body, `type="range"`) // nothing says that the device has a brightness

	store.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Endpoints: []int{15, 242}, Dimmer: ptr(127), CT: ptr(600)})
	contains(t, get(handler, "/zigbee"+lampPath).Body.String(), `hx-post="/zigbee/devices/`+lamp+`/dimmer"`, `value="50"`, "50 %",
		`max="600" value="600"`, "1670 K (600 mired)", "Clusters unknown")

	store.SetClusters(tasmota.ClusterReport{ShortAddress: "0xE1A7", Endpoint: 15, Input: []string{"0x0006", "0xFC0F"}})
	contains(t, get(handler, "/zigbee"+lampPath).Body.String(), "<code>0x0006</code> On/Off", "<code>0xFC0F</code>", "Green Power")

	if w := get(handler, "/zigbee/devices/0x0000000000000001"); w.Code != 404 || !strings.Contains(w.Body.String(), "Unknown device") {
		t.Errorf("unknown device: %d", w.Code)
	}
	if w := get(handler, "/zigbee/devices/0xE1A7"); w.Code != 404 {
		t.Errorf("short address: %d", w.Code)
	}
}

// Controls follow the clusters, also before a value was reported.
func TestControlsFollowClusters(t *testing.T) {
	handler, store, _, _ := setup(t, "")
	const id = "0x0000000000000002"
	path := "/devices/" + id
	store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", IEEEAddress: id, Endpoints: []int{1, 242}})
	contains(t, get(handler, path).Body.String(), path+"/power", "More controls can appear")

	store.SetClusters(tasmota.ClusterReport{ShortAddress: "0x0002", Endpoint: 1, Input: []string{"0x0402"}})
	body := get(handler, path).Body.String()
	contains(t, body, "no functions that can be controlled")
	lacks(t, body, path+"/power", path+"/dimmer")
	contains(t, get(handler, "/").Body.String(), "Not switchable")

	store.SetClusters(tasmota.ClusterReport{ShortAddress: "0x0002", Endpoint: 1, Input: []string{"0x0006", "0x0008", "0x0300"}})
	contains(t, get(handler, path).Body.String(), path+"/power", path+"/dimmer", path+"/color-temperature", "Not reported yet")
}

// Before a probe the type of a lamp decides; known clusters win.
func TestControlsFollowLightType(t *testing.T) {
	const id = "0x0000000000000002"
	path := "/devices/" + id
	for name, test := range map[string]struct {
		model         string
		light         *int
		dimmer, color bool
	}{
		"unknown":       {"Plug", nil, false, false},
		"on/off":        {"Lamp", ptr(0), false, false},
		"dimmable":      {"Lamp", ptr(1), true, false},
		"white":         {"Lamp", ptr(2), true, true},
		"color":         {"Lamp", ptr(3), true, false},
		"color + white": {"Lamp", ptr(5), true, true},
		"by model":      {"Zigbee 3.0 DALI CONV LI", nil, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			handler, store, _, _ := setup(t, "")
			store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", IEEEAddress: id, Endpoints: []int{1}})
			store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", IEEEAddress: id, Model: test.model, Light: test.light})
			body := get(handler, path).Body.String()
			if got := strings.Contains(body, path+"/dimmer"); got != test.dimmer {
				t.Errorf("dimmer = %v", got)
			}
			if got := strings.Contains(body, path+"/color-temperature"); got != test.color {
				t.Errorf("color temperature = %v", got)
			}
			store.SetClusters(tasmota.ClusterReport{ShortAddress: "0x0002", Endpoint: 1, Input: []string{"0x0006"}})
			lacks(t, get(handler, path).Body.String(), path+"/dimmer", path+"/color-temperature")
		})
	}
}

// The light type of the bridge says what the connected lamp can do, whatever
// clusters and values the device reports.
func TestLightTypeExcludesControls(t *testing.T) {
	handler, store, _, _ := setup(t, "")
	const id = "0x0000000000000002"
	path := "/devices/" + id
	store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", IEEEAddress: id, Model: "Zigbee 3.0 DALI CONV LI", Endpoints: []int{1}, Dimmer: ptr(30), CT: ptr(300)})
	store.SetClusters(tasmota.ClusterReport{ShortAddress: "0x0002", Endpoint: 1, Input: []string{"0x0006", "0x0008", "0x0300"}})
	contains(t, get(handler, path).Body.String(), path+"/dimmer", path+"/color-temperature")

	store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", Light: ptr(1)})
	body := get(handler, path).Body.String()
	contains(t, body, path+"/dimmer")
	lacks(t, body, path+"/color-temperature")

	store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", Light: ptr(0)})
	lacks(t, get(handler, path).Body.String(), path+"/dimmer")
}

func TestLampType(t *testing.T) {
	handler, store, _, _ := setup(t, "")
	const id = "0x0000000000000002"
	path := "/devices/" + id
	store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", IEEEAddress: id, Endpoints: []int{1}})
	lacks(t, get(handler, path).Body.String(), `id="light-type"`) // not known to be a lamp

	store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", Dimmer: ptr(30)})
	contains(t, get(handler, path).Body.String(), `id="light-type"`, "Not set", "More controls can appear")

	store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", Light: ptr(0)})
	body := get(handler, path).Body.String()
	contains(t, body, `id="light-type"`, `data-value="0"`, "On/off only</dd>")
	lacks(t, body, "More controls can appear", path+"/dimmer")
}

func TestActions(t *testing.T) {
	handler, store, fake, _ := setup(t, "")
	store.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Dimmer: ptr(100), CT: ptr(250)})
	csrf := token(t, get(handler, lampPath).Body.String())
	invalid := fmt.Errorf("%w: the name must not contain a comma", commands.ErrInvalid)
	for name, test := range map[string]struct {
		path, field, value string
		err                error
		status             int
		call, retarget     string
		text               string
	}{
		"power":         {lampPath + "/power", "power", "on", nil, 202, lamp + " on", "", `id="live"`},
		"dimmer":        {lampPath + "/dimmer", "value", "40", nil, 202, lamp + " dimmer 40", "", `id="live"`},
		"no number":     {lampPath + "/dimmer", "value", "x", nil, 400, "", "", "Invalid value."},
		"ct":            {lampPath + "/color-temperature", "value", "300", nil, 202, lamp + " ct 300", "", `id="live"`},
		"offline":       {lampPath + "/color-temperature", "value", "300", commands.ErrUnavailable, 503, lamp + " ct 300", "", "The bridge is not available."},
		"lamp type":     {lampPath + "/light-type", "value", "1", nil, 202, lamp + " light 1", "", `id="live"`},
		"no lamp type":  {lampPath + "/light-type", "value", "", nil, 400, "", "#light-type-error", "Invalid value."},
		"rename":        {lampPath + "/name", "name", " Desk ", nil, 202, lamp + " name Desk", "", `id="live"`},
		"invalid name":  {lampPath + "/name", "name", "a,b", invalid, 400, lamp + " name a,b", "#name-error", "The name must not contain a comma."},
		"refresh":       {lampPath + "/refresh", "", "", nil, 202, lamp + " refresh", "", `id="live"`},
		"probe":         {lampPath + "/probe", "", "", nil, 202, lamp + " probe", "", `id="live"`},
		"probe busy":    {lampPath + "/probe", "", "", commands.ErrBusy, 409, lamp + " probe", "#probe-error", "still running"},
		"open":          {"/pairing", "pairing", "open", nil, 202, "join true", "", "Found devices"},
		"close":         {"/pairing", "pairing", "close", nil, 202, "join false", "", "Found devices"},
		"pairing value": {"/pairing", "pairing", "99", nil, 400, "", "", "Invalid value."},
		"read again":    {"/refresh", "", "", nil, 202, "refresh", "", "MQTT broker"},
	} {
		t.Run(name, func(t *testing.T) {
			fake.calls, fake.err = nil, test.err
			w := postFrom(handler, "live", test.path, url.Values{"csrf_token": {csrf}, test.field: {test.value}})
			if w.Code != test.status || strings.Join(fake.calls, ";") != test.call || w.Header().Get("HX-Retarget") != test.retarget {
				t.Errorf("status %d, calls %q, retarget %q", w.Code, fake.calls, w.Header().Get("HX-Retarget"))
			}
			contains(t, w.Body.String(), test.text)

			fake.calls = nil
			if w := postFrom(handler, "live", test.path, url.Values{test.field: {test.value}}); w.Code != 403 || len(fake.calls) != 0 {
				t.Errorf("without token: status %d, calls %q", w.Code, fake.calls)
			}
		})
	}
}

// Progress and errors appear at the control they belong to.
func TestCommandState(t *testing.T) {
	handler, store, _, _ := setup(t, "")
	store.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Dimmer: ptr(100)})
	store.BeginCommand(lamp, state.Dimmer)
	body := get(handler, lampPath).Body.String()
	contains(t, body, "Running…")
	if strings.Count(body, "Running…") != 1 || strings.Count(body, " disabled") < 5 {
		t.Errorf("running: %s", body)
	}
	store.EndCommand(lamp, "No answer from the device.")
	contains(t, get(handler, lampPath).Body.String(), "No answer from the device.")
	lacks(t, get(handler, "/").Body.String(), "No answer from the device.") // the list only has the power switch
	store.BeginCommand(lamp, state.Name)
	store.EndCommand(lamp, "No answer from the bridge.")
	contains(t, get(handler, lampPath).Body.String(), "The device could not be renamed")
}

// The line for progress and errors is there before a command starts, so that
// nothing moves when "Running…" appears.
func TestStateLineKeepsItsPlace(t *testing.T) {
	handler, store, _, _ := setup(t, "")
	store.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Power: ptr(true), Dimmer: ptr(100)})
	for _, path := range []string{"/", lampPath} {
		idle := strings.Count(get(handler, path).Body.String(), `class="state-line"`)
		store.BeginCommand(lamp, state.Power)
		body := get(handler, path).Body.String()
		contains(t, body, `<div class="state-line"><span class="command-state" role="status">Running…`)
		if running := strings.Count(body, `class="state-line"`); idle == 0 || running != idle {
			t.Errorf("%s: %d lines, %d while a command runs", path, idle, running)
		}
		store.EndCommand(lamp, "")
	}
}

func TestPairingPage(t *testing.T) {
	handler, store, _, _ := setup(t, "")
	contains(t, get(handler, "/pairing").Body.String(), "Closed", `value="open"`, "Devices that join appear here.")
	store.UpdatePairing(func(p *state.Pairing) {
		p.Open, p.Until, p.Found = true, time.Now().Add(42*time.Second), []string{lamp}
	})
	contains(t, get(handler, "/pairing").Body.String(), `data-countdown="42"`, `value="close"`, `href="`+lampPath+`"`)
	store.UpdateBridge(func(b *state.Bridge) { b.Presence = state.Offline })
	contains(t, get(handler, "/pairing").Body.String(), "bridge is offline", `value="close" disabled`)
}

// The device name of the bridge replaces the topic, live on all pages.
func TestBridgeName(t *testing.T) {
	handler, store, _, _ := setup(t, "")
	contains(t, get(handler, "/").Body.String(), `<span class="bridge-name">bridge</span>`)
	contains(t, get(handler, "/service").Body.String(), `<dd class="text-value">–</dd>`, "<dd>bridge</dd>")
	store.UpdateBridge(func(b *state.Bridge) { b.DeviceName = "Hallway <1>" })
	contains(t, get(handler, "/").Body.String(), `<span class="bridge-name">Hallway &lt;1&gt;</span>`)
	contains(t, get(handler, "/service").Body.String(), `<dd class="text-value">Hallway &lt;1&gt;</dd>`, "<dd>bridge</dd>")
	store.UpdateBridge(func(b *state.Bridge) { b.Presence = state.PresenceUnknown })
	contains(t, get(handler, "/").Body.String(), "no online status for the topic bridge.")
}

// The IP address links to the web interface of the bridge, if it has one.
func TestBridgeAddress(t *testing.T) {
	handler, store, _, _ := setup(t, "")
	const link = `href="http://192.0.2.10/" target="_blank"`
	if body := get(handler, "/").Body.String(); strings.Contains(body, "bridge-host") || strings.Contains(body, "bridge-ip") {
		t.Error("address shown before it is known")
	}
	network := tasmota.Network{Hostname: "tasmota-<1>", IPAddress: "192.0.2.10", WebServer: true}
	store.UpdateBridge(func(b *state.Bridge) { b.Network = network })
	for _, path := range []string{"/", lampPath, "/groups", "/groups/7", "/map", "/pairing", "/service"} {
		body := get(handler, path).Body.String()
		contains(t, body, `<span class="bridge-name">bridge</span>`, "tasmota-&lt;1&gt;", link)
		if n := strings.Count(body, `id="bridge-line"`); n != 1 {
			t.Errorf("%s names the bridge %d times", path, n)
		}
	}
	network.WebServer = false
	store.UpdateBridge(func(b *state.Bridge) { b.Network = network })
	body := get(handler, "/").Body.String()
	contains(t, body, `<span class="bridge-host">192.0.2.10</span>`)
	if strings.Contains(body, link) {
		t.Error("link to a web interface that is switched off")
	}
}

func TestServicePage(t *testing.T) {
	handler, _, fake, _ := setup(t, "")
	contains(t, get(handler, "/service").Body.String(), "never", "Idle")
	at := time.Date(2026, 12, 29, 13, 14, 15, 0, time.UTC)
	fake.stats = commands.Stats{LastMessage: at, Running: "ZbInfo", Waiting: 3, Succeeded: 41, Failed: 2, Reading: true,
		LastFailure: commands.Failure{Command: "ZbSend", Error: "no answer in time", At: at}}
	contains(t, get(handler, "/service").Body.String(), "2026-12-29 13:14:15", "Working", ">41<", "ZbInfo", "ZbSend: no answer in time", "Reading…")
}

// Each page gets the changes of its own region.
func TestEventsOfPages(t *testing.T) {
	handler, store, _, hub := setup(t, "")
	server := httptest.NewServer(handler)
	defer server.Close()
	defer hub.Close()
	const other = "0x0000000000000002"

	open := func(query string) func(want ...string) {
		response, err := server.Client().Get(server.URL + "/events?" + query)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { response.Body.Close() })
		scanner := bufio.NewScanner(response.Body)
		scanner.Buffer(nil, 1<<20)
		return func(want ...string) { // the next region has these texts
			t.Helper()
			for name, data := "", ""; scanner.Scan(); {
				if text, ok := strings.CutPrefix(scanner.Text(), "event: "); ok {
					name = text
				} else if text, ok := strings.CutPrefix(scanner.Text(), "data: "); ok {
					data += text
				} else if name == "snapshot" {
					contains(t, data, want...)
					return
				} else {
					name, data = "", ""
				}
			}
			t.Fatal("stream ended")
		}
	}
	device := open("page=device&device=" + lamp)
	unknown := open("page=device&device=" + other)
	pairing := open("page=pairing")
	service := open("page=service")
	device("0xE1A7")
	unknown("Unknown device")
	pairing("Closed")
	service("Idle")

	store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", IEEEAddress: other, Name: "New"})
	unknown("New")
	store.UpdatePairing(func(p *state.Pairing) {
		p.Open, p.Until, p.Found = true, time.Now().Add(time.Minute), []string{other}
	})
	pairing("Open for new devices", "Reading details")
	store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", Model: "Bulb"})
	pairing("Bulb")
	store.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Dimmer: ptr(254)})
	device("100 %") // the changes of the other device were not sent
	store.SetDeviceList([]tasmota.DeviceRef{})
	device("Unknown device")
	store.UpdateBridge(func(b *state.Bridge) { b.Presence = state.Offline })
	service("bridge is offline")

	if code := get(handler, "/events").Code; code != http.StatusBadRequest {
		t.Errorf("events without page: %d", code)
	}
}

// A battery device that missed a request is asleep, not broken.
func TestSleepingDeviceState(t *testing.T) {
	handler, store, _, _ := setup(t, "")
	store.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Reachable: ptr(false)})
	contains(t, get(handler, lampPath).Body.String(), "Not reachable")
	store.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Values: []tasmota.Value{{Endpoint: 1, Name: "BatteryPercentage", Text: "80"}}})
	for _, path := range []string{"/", lampPath} {
		body := get(handler, path).Body.String()
		contains(t, body, "Asleep")
		lacks(t, body, "Not reachable")
	}
	store.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Reachable: ptr(true)})
	lacks(t, get(handler, lampPath).Body.String(), "Asleep")
}
