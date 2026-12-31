// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/noschvie/tasmota-zigbee-web/internal/commands"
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
	// OnBrightness is set by a telegram to switch on; "" if there is none.
	OnBrightness string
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
	if !view.Linked && !d.Switchable() && !d.Dimmable() && !d.HasContact() && !d.HasHousing() {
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
	if link.Link.OnBrightness > 0 {
		view.OnBrightness = fmt.Sprintf("%d %%", link.Link.OnBrightness)
	}
	add("Switch", "From KNX", link.SwitchState)
	add("Switch status", "To KNX", link.SwitchStatusState)
	add("Brightness", "From KNX", link.BrightnessState)
	add("Dimming", "From KNX", link.DimmingState)
	add("Brightness status", "To KNX", link.BrightnessStatusState)
	add("Contact", "To KNX", link.ContactState)
	add("Housing", "To KNX", link.HousingState)
	return view
}

// knxForm answers with the fields of the dialog and their current values.
func (h *handler) knxForm(w http.ResponseWriter, r *http.Request) {
	device, _, ok := h.State.Device(r.PathValue("device"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	status := h.KNX.Link(device.ID)
	link := status.Link
	// What is linked stays in the form, otherwise saving would end the link.
	fields := KNXFields{
		Contact:  device.HasContact() || link.Contact.Address != "",
		Housing:  device.HasHousing() || link.Housing.Address != "",
		Dimmable: device.Dimmable() || link.Brightness.Address != "" || link.BrightnessStatus.Address != "" || link.Dimming.Address != "" || link.OnBrightness > 0}
	fields.Switchable = device.Switchable() || fields.Dimmable || link.Switch.Address != "" || link.SwitchStatus.Address != ""
	h.render(w, r, http.StatusOK, knxFields(status, fields))
}

// KNXFields says which functions of a device can be linked.
type KNXFields struct{ Switchable, Dimmable, Contact, Housing bool }

// maxChoices limits the list below a field; nobody scrolls further.
const maxChoices = 100

// KNXChoices are the group addresses offered for a field.
type KNXChoices struct {
	Points []knx.Datapoint
	// More were found, but are not shown. Unsuitable have another data type.
	More, Unsuitable int
	Problem          string
}

// knxDatapoints answers with the list below a field for a group address.
func (h *handler) knxDatapoints(w http.ResponseWriter, r *http.Request) {
	use := knx.ForSwitch
	switch r.FormValue("use") {
	case useBrightness:
		use = knx.ForBrightness
	case useDimming:
		use = knx.ForDimming
	}
	var choices KNXChoices
	points, err := h.KNX.Datapoints(r.Context(), r.FormValue("q"))
	if err != nil {
		h.Logger.Warn("the group addresses of the KNX gateway could not be read", "error", err.Error())
		choices.Problem = err.Error()
	}
	for _, point := range points {
		switch {
		case !point.Suits(use):
			choices.Unsuitable++
		case len(choices.Points) == maxChoices:
			choices.More++
		default:
			choices.Points = append(choices.Points, point)
		}
	}
	h.render(w, r, http.StatusOK, knxChoices(choices))
}

func (h *handler) setKNX(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("device")
	if !tasmota.ValidIEEE(id) {
		http.NotFound(w, r)
		return
	}
	status, problem := h.act(w, r, func() error {
		on := 0
		if text := strings.TrimSpace(r.PostForm.Get("on-brightness")); text != "" {
			var err error
			if on, err = strconv.Atoi(text); err != nil || on < 1 {
				return fmt.Errorf("%w: the brightness when switched on must be between 1 and 100 percent", commands.ErrInvalid)
			}
		}
		return h.KNX.SetLink(id, knx.Link{OnBrightness: on,
			Switch: knx.At(r.PostForm.Get("switch")), SwitchStatus: knx.At(r.PostForm.Get("switch-status")),
			Brightness: knx.At(r.PostForm.Get("brightness")), BrightnessStatus: knx.At(r.PostForm.Get("brightness-status")),
			Dimming: knx.At(r.PostForm.Get("dimming")),
			Contact: knx.At(r.PostForm.Get("contact")), Housing: knx.At(r.PostForm.Get("housing")),
		})
	})
	if problem != "" {
		h.answerDialog(w, r, status, "knx", problem)
		return
	}
	h.render(w, r, status, deviceLive(h.detailView(id)))
}
