// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/noschvie/tasmota-zigbee-web/internal/commands"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// Every answer to an action is HTML for htmx: the row or region with the
// running command (202), or with the reason why nothing was sent.

// deviceAction handles an action of one device.
func (h *handler) deviceAction(kind state.CommandKind, run func(id string, form url.Values) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("device")
		if !tasmota.ValidIEEE(id) {
			h.render(w, r, http.StatusBadRequest, missingRow())
			return
		}
		status, problem := h.act(w, r, func() error { return run(id, r.PostForm) })
		h.answerDevice(w, r, status, id, kind, problem)
	}
}

// number reads the field "value" for an action with a number.
func number(action func(id string, value int) error) func(string, url.Values) error {
	return func(id string, form url.Values) error {
		value, err := strconv.Atoi(form.Get("value"))
		if err != nil {
			return commands.ErrInvalid
		}
		return action(id, value)
	}
}

func (h *handler) permitJoin(w http.ResponseWriter, r *http.Request) {
	status, problem := h.act(w, r, func() error {
		switch r.PostForm.Get("pairing") {
		case "open":
			return h.Commands.PermitJoin(true)
		case "close":
			return h.Commands.PermitJoin(false)
		}
		return commands.ErrInvalid
	})
	h.render(w, r, status, pairingLive(h.pairingView(problem)))
}

func (h *handler) refresh(w http.ResponseWriter, r *http.Request) {
	status, problem := h.act(w, r, h.Commands.Refresh)
	h.render(w, r, status, serviceLive(h.serviceView(problem)))
}

// act checks the request, runs the action and returns the status and, if the
// command was not accepted, the reason.
func (h *handler) act(w http.ResponseWriter, r *http.Request, run func() error) (status int, problem string) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		return http.StatusBadRequest, "Invalid request."
	}
	if subtle.ConstantTimeCompare([]byte(r.PostForm.Get("csrf_token")), []byte(accountFrom(r.Context()).CSRFToken)) != 1 {
		return http.StatusForbidden, "The page was out of date. Try again."
	}
	err := run()
	switch {
	case err == nil:
		return http.StatusAccepted, ""
	case errors.Is(err, commands.ErrInvalid):
		return http.StatusBadRequest, sentence(strings.TrimPrefix(err.Error(), commands.ErrInvalid.Error()+": "))
	case errors.Is(err, commands.ErrUnknownDevice):
		return http.StatusNotFound, "This device is no longer known to the bridge."
	case errors.Is(err, commands.ErrUnknownGroup):
		return http.StatusNotFound, "This group does not exist any more."
	case errors.Is(err, commands.ErrBusy):
		return http.StatusConflict, "Another command is still running."
	case errors.Is(err, commands.ErrIncomplete):
		return http.StatusConflict, sentence(err.Error())
	case errors.Is(err, commands.ErrUnavailable):
		return http.StatusServiceUnavailable, "The bridge is not available."
	}
	return http.StatusServiceUnavailable, sentence(err.Error())
}

func sentence(text string) string { return capitalize(text) + "." }

func capitalize(text string) string { return strings.ToUpper(text[:1]) + text[1:] }

// dialogKinds are the commands that are started from a dialog. Its error line
// has the id "<kind>-error".
var dialogKinds = []state.CommandKind{state.Name, state.Probe, state.Light, state.Remove, state.ReadAttribute, state.WriteAttribute,
	state.SetReporting, state.Bind, state.Unbind}

// answerDevice answers with what the action was started from: a row of the
// device list, the region of the device page, or a dialog.
func (h *handler) answerDevice(w http.ResponseWriter, r *http.Request, status int, id string, kind state.CommandKind, problem string) {
	if problem != "" && slices.Contains(dialogKinds, kind) {
		h.answerDialog(w, r, status, string(kind), problem)
		return
	}
	if r.Header.Get("HX-Target") == liveID {
		view := h.detailView(id)
		view.Device.setProblem(kind, problem)
		h.render(w, r, status, deviceLive(view))
		return
	}
	device, bridge, ok := h.State.Device(id)
	if !ok {
		h.render(w, r, http.StatusNotFound, missingRow())
		return
	}
	view := h.deviceView(device, bridge)
	view.setProblem(kind, problem)
	h.render(w, r, status, deviceRow(view))
}

// answerDialog shows a problem in a dialog, which stays open, so that what was
// typed is not lost. Its error line has the id "<dialog>-error".
func (h *handler) answerDialog(w http.ResponseWriter, r *http.Request, status int, dialog, problem string) {
	w.Header().Set("HX-Retarget", "#"+dialog+"-error")
	w.Header().Set("HX-Reswap", "innerHTML")
	h.render(w, r, status, dialogProblem(problem))
}
