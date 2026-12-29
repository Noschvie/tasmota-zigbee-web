// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"

	"github.com/noschvie/tasmota-zigbee-web/internal/knx"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// KNXView is the link of a device to group addresses.
type KNXView struct {
	Linked bool
	// Problem is why nothing arrives from the bus at the moment.
	Problem string
	// Dropped is why the last telegram was not carried out.
	Dropped string
	Rows    []KNXRow
}

// KNXRow is one group address.
type KNXRow struct {
	Label, Direction, Address, Title string
	Value, At                        string
	Problem                          string
	Waiting                          bool
}

// KNXServiceView is the tile on the service page.
type KNXServiceView struct {
	Indicator, Label, Problem string
	Linked                    int
	LastTelegram, LastStatus  string
}

// knxView returns nil if there is nothing to link.
func (h *handler) knxView(d state.Device) *KNXView {
	if h.KNX == nil {
		return nil
	}
	link := h.KNX.Link(d.ID)
	view := &KNXView{Linked: link.Link != knx.Link{}, Dropped: link.Dropped}
	if !view.Linked && !d.Switchable() && !d.Dimmable() {
		return nil
	}
	if status := h.KNX.Status(); !status.Connected {
		view.Problem = status.Problem
	}
	add := func(label, direction string, a knx.AddressStatus) {
		if a.Address == "" {
			return
		}
		row := KNXRow{Label: label, Direction: direction, Address: a.Address, Title: a.Title, Value: a.Value, Problem: a.Problem, Waiting: a.Waiting}
		if !a.At.IsZero() {
			row.At = h.reportedAt(a.At)
		}
		view.Rows = append(view.Rows, row)
	}
	add("Switch", "From KNX", link.SwitchState)
	add("Switch status", "To KNX", link.SwitchStatusState)
	add("Brightness", "From KNX", link.BrightnessState)
	add("Brightness status", "To KNX", link.BrightnessStatusState)
	return view
}

// knxForm answers with the fields of the dialog and their current values.
func (h *handler) knxForm(w http.ResponseWriter, r *http.Request) {
	device, _, ok := h.State.Device(r.PathValue("device"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	link := h.KNX.Link(device.ID).Link
	h.render(w, r, http.StatusOK, knxFields(link, device.Dimmable() || link.Brightness != "" || link.BrightnessStatus != ""))
}

func (h *handler) setKNX(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("device")
	if !tasmota.ValidIEEE(id) {
		http.NotFound(w, r)
		return
	}
	status, problem := h.act(w, r, func() error {
		return h.KNX.SetLink(id, knx.Link{
			Switch: r.PostForm.Get("switch"), SwitchStatus: r.PostForm.Get("switch-status"),
			Brightness: r.PostForm.Get("brightness"), BrightnessStatus: r.PostForm.Get("brightness-status"),
		})
	})
	if problem != "" {
		h.answerDialog(w, r, status, "knx", problem)
		return
	}
	h.render(w, r, status, deviceLive(h.detailView(id)))
}
