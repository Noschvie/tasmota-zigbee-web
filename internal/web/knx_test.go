// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"fmt"
	"log/slog"
	"net/url"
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
}

func (f *fakeKNX) Status() knx.Status         { return f.status }
func (f *fakeKNX) Link(string) knx.LinkStatus { return f.link }
func (f *fakeKNX) SetLink(_ string, link knx.Link) error {
	if f.err == nil {
		f.link.Link = link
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
	handler := NewHandler(Dependencies{State: store, Commands: fake, Live: hub, KNX: module, Logger: slog.New(slog.DiscardHandler)})

	page := get(handler, lampPath).Body.String()
	contains(t, page, `aria-label="KNX"`, "Not linked", `id="knx-dialog"`)
	contains(t, get(handler, "/service").Body.String(), "KNX gateway", "Not connected", "Gateway gone.")

	form := url.Values{"csrf_token": {token(t, page)}, "switch": {"1/1/1"}, "switch-status": {"1/1/2"}}
	w := postFrom(handler, "live", lampPath+"/knx", form)
	if want := (knx.Link{Switch: "1/1/1", SwitchStatus: "1/1/2"}); w.Code != 202 || module.link.Link != want {
		t.Errorf("status %d, link %+v", w.Code, module.link.Link)
	}
	module.link.SwitchState = knx.AddressStatus{Address: "1/1/1", Title: "<b>Button</b>", Waiting: true}
	module.link.SwitchStatusState = knx.AddressStatus{Address: "1/1/2", Problem: "Not writable."}
	module.link.Dropped = "Too late."
	page = get(handler, lampPath).Body.String()
	contains(t, page, "&lt;b&gt;Button&lt;/b&gt;", "Waiting", "Not writable.", "Too late.", "Gateway gone.")
	fields := get(handler, lampPath+"/knx").Body.String()
	contains(t, fields, `value="1/1/1"`, `value="1/1/2"`)
	lacks(t, fields, `name="brightness"`) // the lamp can only be switched

	store.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Dimmer: ptr(120)})
	form.Set("on-brightness", " 20 ")
	if w := postFrom(handler, "live", lampPath+"/knx", form); w.Code != 202 || module.link.Link.OnBrightness != 20 {
		t.Errorf("status %d, link %+v", w.Code, module.link.Link)
	}
	contains(t, get(handler, lampPath).Body.String(), "On sets 20 %")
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
