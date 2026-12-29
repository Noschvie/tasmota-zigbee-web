// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/url"
	"strings"
	"testing"

	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

func TestReportingPanel(t *testing.T) {
	handler, store, _, _ := setup(t, "")
	contains(t, get(handler, lampPath).Body.String(), "Nothing to set up yet", "Not read yet. The device itself")
	store.SetClusters(tasmota.ClusterReport{ShortAddress: "0xE1A7", Endpoint: 15, Input: []string{"0x0006", "0x0008", "0x0300"}, Output: []string{"0x0019"}})
	contains(t, get(handler, lampPath).Body.String(), "Edit reports of Dimmer", "Edit reports of Hue", "Not read yet")
	light := state.LightDimmable
	store.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Light: &light})
	store.SetReporting("0xE1A7", []tasmota.Reporting{
		{Target: tasmota.Target{Endpoint: 15, Cluster: 6}, Min: 1, Max: 3600},
		{Target: tasmota.Target{Endpoint: 15, Cluster: 8}, Min: 5, Max: 90, Change: 12}})
	body := get(handler, lampPath).Body.String()
	contains(t, body, "1 s to 1 h", "5 s to 90 s", "12 of 254", "Every change")
	lacks(t, body, "Edit reports of Hue", "Edit reports of CT", "binding is missing") // white only; bindings unknown
	store.UpdateBridge(func(b *state.Bridge) { b.IEEEAddress = "0x00124B00AABBCC00" })
	store.SetBindings("0xE1A7", state.Bindings{List: []tasmota.Binding{
		{Endpoint: 15, Cluster: 6, ToDevice: "0x00124B00AABBCC00", ToEndpoint: 1},
		{Endpoint: 15, Cluster: 6, ToDevice: "0x000D6F0000000099", ToEndpoint: 1},
		{Endpoint: 15, Cluster: 6, ToGroup: 7}}})
	body = get(handler, lampPath).Body.String()
	contains(t, body, "The bridge", "15/0006/bridge/1", "15/0006/group/7", "Unknown device", "0x000D6F0000000099")
	if n := strings.Count(body, "binding is missing"); n != 1 { // of the cluster 0x0008
		t.Errorf("%d missing bindings", n)
	}
	if n := strings.Count(body, `data-dialog="unbind-dialog"`); n != 2 { // the bridge cannot name the unknown device
		t.Errorf("%d bindings can be removed", n)
	}
	store.SetBindings("0xE1A7", state.Bindings{Unsupported: true})
	contains(t, get(handler, lampPath).Body.String(), "does not list its bindings")

	form := get(handler, lampPath+"/reporting/edit?attribute=15/0008/0000").Body.String()
	contains(t, form, `value="15/0008/0000"`, `name="min"`, `value="5"`, `value="90"`, `value="12"`, "(of 254)")
	lacks(t, form, "suggestion")
	form = get(handler, lampPath+"/reporting/edit?attribute=15/0006/0000").Body.String()
	lacks(t, form, `name="change"`)
	if w := get(handler, lampPath+"/reporting/edit?attribute=1/0000/0005"); w.Code != 404 {
		t.Errorf("other attribute: status %d", w.Code)
	}
}

func TestBindForm(t *testing.T) {
	handler, store, _, _ := setup(t, "")
	contains(t, get(handler, lampPath+"/bindings/add").Body.String(), "No cluster of this device")
	store.SetClusters(tasmota.ClusterReport{ShortAddress: "0xE1A7", Endpoint: 15, Input: []string{"0x0000", "0x0006"}, Output: []string{"0x0008", "0x0019"}})
	store.CreateGroup(7, "Shelf")
	store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", IEEEAddress: "0x0000000000000002", Name: "Other"})
	body := get(handler, lampPath+"/bindings/add").Body.String()
	contains(t, body, "Endpoint 15 · reports its values", `value="15/0006"`, "Endpoint 15 · sends commands", `value="15/0008"`,
		`value="bridge/1"`, `value="group/7"`, `value="0x0000000000000002/1"`)
	lacks(t, body, "15/0000", "15/0019", lamp)
}

func TestReportingActions(t *testing.T) {
	handler, _, fake, _ := setup(t, "")
	csrf := token(t, get(handler, lampPath).Body.String())
	for name, test := range map[string]struct {
		action   string
		form     url.Values
		status   int
		call     string
		retarget string
		text     string
	}{
		"read":        {"reporting/read", url.Values{}, 202, " read reporting", "", `id="live"`},
		"set":         {"reporting", url.Values{"attribute": {"15/0006/0000"}, "reports": {"on"}, "min": {"1"}, "max": {"60"}}, 202, ` {"Config":{"0006/0000":{"MaxInterval":60,"MinInterval":1}},"Device":"0xE1A7","Endpoint":15}`, "", `id="live"`},
		"off":         {"reporting", url.Values{"attribute": {"15/0006/0000"}, "reports": {"off"}, "min": {"x"}}, 202, ` {"Config":{"0006/0000":{"MaxInterval":65535,"MinInterval":0}},"Device":"0xE1A7","Endpoint":15}`, "", `id="live"`},
		"invalid":     {"reporting", url.Values{"attribute": {"15/0006/0000"}, "min": {"x"}, "max": {"60"}}, 400, "", "#set-reporting-error", "The shortest time must be"},
		"nothing":     {"reporting", url.Values{}, 400, "", "#set-reporting-error", "Choose an attribute."},
		"bindings":    {"bindings/read", url.Values{}, 202, " read bindings", "", `id="live"`},
		"bind":        {"bindings", url.Values{"source": {"15/0006"}, "target": {"group/7"}}, 202, " bind {Endpoint:15 Cluster:6 ToGroup:7 ToDevice: ToEndpoint:0}", "", `id="live"`},
		"bind bridge": {"bindings", url.Values{"source": {"15/0006"}, "target": {"bridge/1"}}, 202, " bind {Endpoint:15 Cluster:6 ToGroup:0 ToDevice: ToEndpoint:1}", "", `id="live"`},
		"bind none":   {"bindings", url.Values{"source": {"15/0006"}}, 400, "", "#bind-error", "Choose a cluster and a target."},
		"bind odd":    {"bindings", url.Values{"source": {"15/0006"}, "target": {"x/1"}}, 400, "", "#bind-error", "Choose a cluster and a target."},
		"unbind":      {"bindings/remove", url.Values{"binding": {"15/0006/" + lamp + "/2"}}, 202, " unbind {Endpoint:15 Cluster:6 ToGroup:0 ToDevice:" + lamp + " ToEndpoint:2}", "", `id="live"`},
	} {
		t.Run(name, func(t *testing.T) {
			fake.calls = nil
			test.form.Set("csrf_token", csrf)
			w := postFrom(handler, "live", lampPath+"/"+test.action, test.form)
			want := test.call
			if want != "" {
				want = lamp + want
			}
			if w.Code != test.status || strings.Join(fake.calls, ";") != want || w.Header().Get("HX-Retarget") != test.retarget {
				t.Errorf("status %d, calls %q, retarget %q", w.Code, fake.calls, w.Header().Get("HX-Retarget"))
			}
			contains(t, w.Body.String(), test.text)
			fake.calls = nil
			test.form.Del("csrf_token")
			if w := postFrom(handler, "live", lampPath+"/"+test.action, test.form); w.Code != 403 || len(fake.calls) != 0 {
				t.Errorf("without token: status %d, calls %q", w.Code, fake.calls)
			}
		})
	}
}
