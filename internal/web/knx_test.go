// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/noschvie/tasmota-zigbee-web/internal/commands"
	"github.com/noschvie/tasmota-zigbee-web/internal/knx"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

type fakeKNX struct {
	status knx.Status
	link   knx.LinkStatus
	err    error
	points []knx.Datapoint
	search string
}

func (f *fakeKNX) Status() knx.Status { return f.status }
func (f *fakeKNX) Datapoints(_ context.Context, search string) ([]knx.Datapoint, error) {
	f.search = search
	return f.points, f.err
}
func (f *fakeKNX) Link(string) knx.LinkStatus { return f.link }
func (f *fakeKNX) SetLink(_ string, link knx.Link) error {
	if f.err == nil {
		f.link.Link = link
		f.link.SwitchState.Address, f.link.SwitchStatusState.Address = link.Switch.Address, link.SwitchStatus.Address
	}
	return f.err
}

func TestWithoutKNX(t *testing.T) {
	handler, _, _, _ := setup(t, "")
	lacks(t, get(handler, lampPath).Body.String(), "KNX")
	lacks(t, get(handler, "/service").Body.String(), "KNX")
	if w := get(handler, lampPath+"/knx"); w.Code != 404 {
		t.Errorf("status %d", w.Code)
	}
}

func TestKNX(t *testing.T) {
	_, store, fake, hub := setup(t, "")
	module := &fakeKNX{status: knx.Status{Problem: "Gateway gone."}}
	handler := NewHandler(Dependencies{Bridges: []Bridge{{State: store, Commands: fake, Live: hub, KNX: module}}, Logger: slog.New(slog.DiscardHandler)})

	page := get(handler, lampPath).Body.String()
	contains(t, page, `aria-label="KNX"`, "Not linked", `id="knx-dialog"`)
	contains(t, get(handler, "/service").Body.String(), "KNX gateway", "Not connected", "Gateway gone.")

	form := url.Values{"csrf_token": {token(t, page)}, "switch": {"1/1/1"}, "switch-status": {"1/1/2"}}
	w := postFrom(handler, "live", lampPath+"/knx", form)
	if want := (knx.Link{Switch: knx.At("1/1/1"), SwitchStatus: knx.At("1/1/2")}); w.Code != 202 || module.link.Link != want {
		t.Errorf("status %d, link %+v", w.Code, module.link.Link)
	}
	contains(t, get(handler, lampPath+"/knx").Body.String(), `data-lookup="/knx/datapoints?use=switch"`)
	module.link.SwitchState = knx.AddressStatus{Address: "1/1/1", Title: "<b>Button</b>", Waiting: true}
	module.link.SwitchStatusState = knx.AddressStatus{Address: "1/1/2", Problem: "Not writable."}
	module.link.Dropped = "Too late."
	page = get(handler, lampPath).Body.String()
	contains(t, page, "&lt;b&gt;Button&lt;/b&gt;", "Waiting", "Not writable.", "Too late.", "Gateway gone.")
	fields := get(handler, lampPath+"/knx").Body.String()
	contains(t, fields, `value="1/1/1"`, `value="1/1/2"`, "&lt;b&gt;Button&lt;/b&gt;")
	lacks(t, fields, `name="brightness"`) // the lamp can only be switched

	store.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Dimmer: ptr(120)})
	form.Set("on-brightness", " 20 ")
	if w := postFrom(handler, "live", lampPath+"/knx", form); w.Code != 202 || module.link.Link.OnBrightness != 20 {
		t.Errorf("status %d, link %+v", w.Code, module.link.Link)
	}
	form.Set("dimming", "1/1/8")
	if w := postFrom(handler, "live", lampPath+"/knx", form); w.Code != 202 || module.link.Link.Dimming != knx.At("1/1/8") {
		t.Errorf("status %d, link %+v", w.Code, module.link.Link)
	}
	module.link.DimmingState = knx.AddressStatus{Address: "1/1/8", Value: "Brighter"}
	contains(t, get(handler, lampPath).Body.String(), "On sets 20 %", "Dimming", "1/1/8", "Brighter")
	contains(t, get(handler, lampPath+"/knx").Body.String(), `name="dimming" value="1/1/8"`, `data-lookup="/knx/datapoints?use=dimming"`)
	contains(t, get(handler, lampPath+"/knx").Body.String(), `name="on-brightness" value="20"`)
	for _, text := range []string{"0", "bright"} {
		form.Set("on-brightness", text)
		if w := postFrom(handler, "live", lampPath+"/knx", form); w.Code != 400 {
			t.Errorf("%q: status %d", text, w.Code)
		}
	}
	form.Del("on-brightness")

	module.err = fmt.Errorf("%w: bad address", commands.ErrInvalid)
	w = postFrom(handler, "live", lampPath+"/knx", form)
	if w.Code != 400 || w.Header().Get("HX-Retarget") != "#knx-error" || !strings.Contains(w.Body.String(), "Bad address.") {
		t.Errorf("status %d, %s", w.Code, w.Body)
	}
	form.Set("csrf_token", "x")
	if w := post(handler, lampPath+"/knx", form); w.Code != 403 {
		t.Errorf("without token: status %d", w.Code)
	}
}

func TestKNXContacts(t *testing.T) {
	_, store, fake, hub := setup(t, "")
	module := &fakeKNX{}
	handler := NewHandler(Dependencies{Bridges: []Bridge{{State: store, Commands: fake, Live: hub, KNX: module}}, Logger: slog.New(slog.DiscardHandler)})
	const path = "/devices/0x0000000000000002"
	report := func(model string, values ...tasmota.Value) {
		store.Report(tasmota.DeviceReport{ShortAddress: "0x0002", IEEEAddress: "0x0000000000000002", Name: "Door", Model: model,
			Values: append(values, tasmota.Value{Endpoint: 1, Name: "BatteryPercentage", Text: "90"})})
	}
	report("Other")
	lacks(t, get(handler, path).Body.String(), `aria-label="KNX"`)
	report("Other", tasmota.Value{Endpoint: 1, Name: "Contact", Text: "1"})
	fields := get(handler, path+"/knx").Body.String()
	contains(t, fields, `name="contact"`)
	lacks(t, fields, `name="switch"`, `name="housing"`, `name="brightness"`)
	report("SNZB-04P") // known by its model, also before a report
	contains(t, get(handler, path+"/knx").Body.String(), `name="contact"`, `name="housing"`)

	form := url.Values{"csrf_token": {token(t, get(handler, path).Body.String())}, "contact": {"1/2/1"}, "housing": {"1/2/2"}}
	w := postFrom(handler, "live", path+"/knx", form)
	if want := (knx.Link{Contact: knx.At("1/2/1"), Housing: knx.At("1/2/2")}); w.Code != 202 || module.link.Link != want {
		t.Errorf("status %d, link %+v", w.Code, module.link.Link)
	}
	module.link.ContactState = knx.AddressStatus{Address: "1/2/1", Value: "Open (1)"}
	module.link.HousingState = knx.AddressStatus{Address: "1/2/2", Value: "Closed (0)"}
	contains(t, get(handler, path).Body.String(), "1/2/1", "Open (1)", "1/2/2", "Closed (0)")
}

func TestKNXDatapoints(t *testing.T) {
	_, store, fake, hub := setup(t, "")
	module := &fakeKNX{points: []knx.Datapoint{
		{Address: "1/1/1", Title: "<b>Button</b>", Type: "1.001"}, {Address: "1/1/3", Title: "Level", Type: "5.001"}, {Address: "1/1/7", Title: "Untyped"},
		{Address: "1/1/8", Title: "Long press", Type: "3.007"}}}
	handler := NewHandler(Dependencies{Bridges: []Bridge{{State: store, Commands: fake, Live: hub, KNX: module}}, Logger: slog.New(slog.DiscardHandler)})

	list := get(handler, "/knx/datapoints?use=switch&q=a+b").Body.String()
	contains(t, list, `data-address="1/1/1"`, "&lt;b&gt;Button&lt;/b&gt;", `data-address="1/1/7"`, "No data type", "another data type: 2.")
	lacks(t, list, "Level")
	if module.search != "a b" {
		t.Errorf("search %q", module.search)
	}
	list = get(handler, "/knx/datapoints?use=brightness").Body.String()
	contains(t, list, "Level", "Untyped")
	lacks(t, list, "Button")

	list = get(handler, "/knx/datapoints?use=dimming").Body.String()
	contains(t, list, "Long press", "Untyped")
	lacks(t, list, "Level")

	module.points = slices.Repeat(module.points[:1], maxChoices+5)
	contains(t, get(handler, "/knx/datapoints?use=switch").Body.String(), "5 more.")
	contains(t, get(handler, "/knx/datapoints?use=brightness").Body.String(), "No group address found.")
	module.err = errors.New("gateway <gone>")
	contains(t, get(handler, "/knx/datapoints?use=switch").Body.String(), "gateway &lt;gone&gt;", "still type an address")
}
