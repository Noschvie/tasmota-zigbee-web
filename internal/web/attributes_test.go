// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/commands"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

func TestReadings(t *testing.T) {
	handler, store, _, _ := setup(t, "")
	const id = "0x0000000000000002"
	store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", IEEEAddress: id, Live: true, Values: []tasmota.Value{
		{Endpoint: 1, Name: "BatteryPercentage", Text: "87"}, {Endpoint: 1, Name: "Contact", Text: "1"},
		{Endpoint: 1, Name: "Odd", Text: "<i>"}, {Endpoint: 1, Name: "Temperature", Text: "21.72"}}})
	contains(t, get(handler, "/").Body.String(), "21.72\u00a0°C · Open")
	body := get(handler, "/devices/"+id).Body.String()
	contains(t, body, `aria-label="Readings"`, "21.72 °C", "87 %", "Contact", "&lt;i&gt;")
	lacks(t, body, "/power") // it runs on a battery, and nothing says that it can be switched
	// A lamp has no readings.
	lacks(t, get(handler, lampPath).Body.String(), `aria-label="Readings"`)
}

// Some models report the contact in their housing as an attribute of the
// manufacturer instead of the tamper bit of the zone status.
func TestHousing(t *testing.T) {
	const id, open, closed = "0x0000000000000002", "Tampered with", "Closed"
	for name, test := range map[string]struct {
		model, attribute, tamper string
		want                     string // "" for no reading
		summary                  string // in the device list
	}{
		"open":          {"SNZB-04P", "1", "0", open, "Housing\u00a0open"},
		"closed":        {"SNZB-04P", "0", "0", closed, "Housing\u00a0closed"},
		"not reported":  {"SNZB-04P", "", "0", "", ""},
		"other model":   {"TRVZB", "1", "", "", ""},
		"zone status":   {"Other", "", "1", open, ""},
		"zone status 0": {"Other", "", "0", closed, ""},
	} {
		t.Run(name, func(t *testing.T) {
			h := &handler{Dependencies: Dependencies{Location: time.UTC}}
			var values []state.Value
			for name, text := range map[string]string{"FC11/2000": test.attribute, "Tamper": test.tamper} {
				if text != "" {
					values = append(values, state.Value{Value: tasmota.Value{Endpoint: 1, Name: name, Text: text}})
				}
			}
			views, summary := h.readingViews(state.Device{ID: id, Model: test.model, Values: values})
			if summary != test.summary {
				t.Errorf("summary %q", summary)
			}
			if test.want == "" && len(views) == 0 {
				return
			}
			if len(views) != 1 || views[0].Label != "Housing" || views[0].Text != test.want {
				t.Errorf("%+v", views)
			}
		})
	}
}

func TestAttributeDialogs(t *testing.T) {
	handler, store, _, _ := setup(t, "")
	store.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Endpoints: []int{15, 242}, Values: []tasmota.Value{{Endpoint: 15, Name: "OnLevel", Text: "254"}}})
	contains(t, get(handler, lampPath+"/attributes/read").Body.String(), "clusters of the device are not known", "15/0000/0005", `value="15"`)
	store.SetClusters(tasmota.ClusterReport{ShortAddress: "0xE1A7", Endpoint: 15, Input: []string{"0x0006", "0x0008"}})
	read, write := get(handler, lampPath+"/attributes/read").Body.String(), get(handler, lampPath+"/attributes/write").Body.String()
	contains(t, read, "15/0006/0000", "OnLevel (254)", "Other attribute")
	lacks(t, read, "15/0000/0005", `name="value"`, "242", "not known")
	contains(t, write, "15/0008/0011", `name="value"`, `name="type"`)
	lacks(t, write, "15/0006/0000") // read only
	if w := get(handler, "/devices/0x0000000000000009/attributes/read"); w.Code != 404 {
		t.Errorf("unknown device: status %d", w.Code)
	}
}

func TestAttributeActions(t *testing.T) {
	handler, _, fake, _ := setup(t, "")
	csrf := token(t, get(handler, lampPath).Body.String())
	other := func(endpoint, cluster, id string) url.Values {
		return url.Values{"attribute": {"other"}, "endpoint": {endpoint}, "cluster": {cluster}, "id": {id}, "type": {"32"}, "value": {"5"}}
	}
	for name, test := range map[string]struct {
		action   string
		form     url.Values
		err      error
		status   int
		call     string
		retarget string
		text     string
	}{
		"read":          {"attributes/read", url.Values{"attribute": {"15/0008/0011"}}, nil, 202, " read {15 8 17}", "", `id="live"`},
		"read other":    {"attributes/read", other("2", " 0xFC00 ", "1"), nil, 202, " read {2 64512 1}", "", `id="live"`},
		"nothing":       {"attributes/read", url.Values{}, nil, 400, "", "#read-attribute-error", "Choose an attribute."},
		"no endpoint":   {"attributes/read", other("", "8", "1"), nil, 400, "", "#read-attribute-error", "The endpoint must be"},
		"no cluster":    {"attributes/read", other("1", "xyz", "1"), nil, 400, "", "#read-attribute-error", "The cluster must be"},
		"busy":          {"attributes/read", url.Values{"attribute": {"15/0008/0011"}}, commands.ErrBusy, 409, " read {15 8 17}", "#read-attribute-error", "still running"},
		"write":         {"attributes/write", url.Values{"attribute": {"15/0008/0011"}, "value": {"9"}}, nil, 202, ` {"Device":"0xE1A7","Endpoint":15,"Write":{"0008/0011%20":9}}`, "", `id="live"`},
		"write other":   {"attributes/write", other("2", "FC00", "0001"), nil, 202, ` {"Device":"0xE1A7","Endpoint":2,"Write":{"FC00/0001%20":5}}`, "", `id="live"`},
		"invalid value": {"attributes/write", url.Values{"attribute": {"15/0008/0011"}, "value": {"x"}}, nil, 400, "", "#write-attribute-error", "The value must be a number."},
		"read only":     {"attributes/write", url.Values{"attribute": {"15/0006/0000"}, "value": {"1"}}, nil, 400, "", "#write-attribute-error", "Power can only be read."},
		"keys":          {"attributes/write", other("1", "0021", "0020"), nil, 400, "", "#write-attribute-error", "security keys"},
		"remove":        {"remove", url.Values{}, nil, 202, " remove", "", `id="live"`},
		"remove busy":   {"remove", url.Values{}, commands.ErrBusy, 409, " remove", "#remove-error", "still running"},
	} {
		t.Run(name, func(t *testing.T) {
			fake.calls, fake.err = nil, test.err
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

func TestDeviceSections(t *testing.T) {
	handler, _, _, _ := setup(t, "")
	body := get(handler, lampPath).Body.String()
	for _, key := range []string{"attributes", "reporting", "bindings", "endpoints"} {
		contains(t, body, `data-section="`+key+`"`, `data-toggle="`+key+`"`, `aria-controls="`+key+`-body"`, `id="`+key+`-body"`)
	}
	contains(t, body, "device-heading", `aria-label="Status"`)
}
