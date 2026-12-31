// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/a-h/templ"

	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// Every page has a live region: the part that depends on the state. The event
// stream of the page sends it whenever something in it has changed.

// Names of the pages, also in the address of their event stream.
const (
	pageDevices = "devices"
	pageDevice  = "device"
	pageGroups  = "groups"
	pageGroup   = "group"
	pageMap     = "map"
	pagePairing = "pairing"
	pageService = "service"
)

func (h *handler) meta(title, nav string, events url.Values) PageMeta {
	return PageMeta{Title: title, Nav: nav, Events: "/events?" + events.Encode(), Version: h.Version, AssetVersion: h.assetVersion, Bridges: h.bridgeTree(nav, events.Get("device"))}
}

func (h *handler) devices(w http.ResponseWriter, r *http.Request) {
	view := h.devicesView()
	h.render(w, r, http.StatusOK, DevicesPage(h.meta("Devices", pageDevices, url.Values{"page": {pageDevices}}), view))
}

// device shows one device. The page of an unknown device follows the stream
// too: after a start the devices are only known once the bridge has answered.
func (h *handler) device(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("device")
	if !tasmota.ValidIEEE(id) {
		http.NotFound(w, r)
		return
	}
	view := h.detailView(id)
	status := http.StatusOK
	if !view.Known {
		status = http.StatusNotFound
	}
	h.render(w, r, status, DevicePage(h.meta(view.Title(), pageDevices, url.Values{"page": {pageDevice}, "device": {id}}), view))
}

func (h *handler) pairing(w http.ResponseWriter, r *http.Request) {
	h.render(w, r, http.StatusOK, PairingPage(h.meta("Pairing", pagePairing, url.Values{"page": {pagePairing}}), h.pairingView("")))
}

func (h *handler) service(w http.ResponseWriter, r *http.Request) {
	h.render(w, r, http.StatusOK, ServicePage(h.meta("Service", pageService, url.Values{"page": {pageService}}), h.serviceView("")))
}

// events is the event stream of one page. It starts with a snapshot, so a
// page is up to date after every reconnect; afterwards it sends the current
// state of what has changed. It ends with the session, at the latest with the
// next heartbeat.
func (h *handler) events(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("device")
	var region func() templ.Component
	// affected says whether the region depends on these devices.
	affected := func([]string) bool { return false }
	groups := false // whether the region depends on the groups
	page := r.URL.Query().Get("page")
	nav := page
	switch page {
	case pageDevice:
		nav = pageDevices
	case pageGroup:
		nav = pageGroups
	}
	switch page {
	case pageDevices:
		region = func() templ.Component { return devicesLive(h.devicesView()) }
	case pageDevice:
		region = func() templ.Component { return deviceLive(h.detailView(id)) }
		affected = func(ids []string) bool { return slices.Contains(ids, id) }
		groups = true
	case pageGroups:
		region = func() templ.Component { return groupsLive(h.groupsView("")) }
		affected = func(ids []string) bool {
			return slices.ContainsFunc(h.State.Snapshot().Groups, func(g state.Group) bool { return slices.ContainsFunc(ids, g.Has) })
		}
		groups = true
	case pageGroup:
		number, _ := strconv.Atoi(r.URL.Query().Get("group"))
		region = func() templ.Component { return groupLive(h.groupDetail(number)) }
		affected = func(ids []string) bool {
			group, _ := h.State.Group(number)
			return slices.ContainsFunc(ids, group.Has)
		}
		groups = true
	case pageMap:
		region = func() templ.Component { return mapLive(h.mapView("")) }
		changed := h.mapChanged()
		affected = func([]string) bool { return changed() }
	case pagePairing:
		region = func() templ.Component { return pairingLive(h.pairingView("")) }
		affected = func(ids []string) bool {
			found := h.State.Bridge().Pairing.Found
			return slices.ContainsFunc(ids, func(id string) bool { return slices.Contains(found, id) })
		}
	case pageService:
		region = func() templ.Component { return serviceLive(h.serviceView("")) }
	default:
		http.Error(w, "unknown page", http.StatusBadRequest)
		return
	}

	// Subscribe before the snapshot, so that no change is lost in between.
	sub, err := h.Live.Subscribe()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	defer sub.Unsubscribe()

	// Ends the subscriptions of the other bridges with the stream.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	others, err := h.watchBridges(ctx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}

	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Accel-Buffering", "no") // nginx: do not buffer the stream
	stream := &eventStream{w: w, rc: http.NewResponseController(w), ctx: r.Context()}

	last := ""
	sendRegion := func() {
		if html := stream.render(region()); stream.err == nil && html != last {
			last = html
			stream.event("snapshot", html)
		}
	}
	sendBridge := func() {
		bridge := newBridgeView(h.State.Bridge())
		stream.component("bridge", statusSegments(bridge))
		switch page {
		case pageDevices, pageMap, pagePairing, pageService: // elsewhere it is part of the region
			stream.component("bridge-line", bridgeLine(page, bridge))
		}
	}

	lastTree := ""
	sendBridges := func() {
		tree := h.bridgeTree(nav, id)
		if len(tree) == 0 {
			return
		}
		// Most reports change nothing in it.
		if html := stream.render(bridgeTree(tree)); stream.err == nil && html != lastTree {
			lastTree = html
			stream.event("bridges", html)
		}
	}

	stream.text("retry: " + strconv.FormatInt(retryDelay.Milliseconds(), 10) + "\n\n")
	sendBridge()
	sendBridges()
	sendRegion()
	ping := time.NewTicker(heartbeat)
	defer ping.Stop()
	// The numbers of the service page change without a message to the hub.
	var numbers <-chan time.Time
	if page == pageService {
		ticker := time.NewTicker(serviceInterval)
		defer ticker.Stop()
		numbers = ticker.C
	}
	for h.signedIn(r) && stream.flush() == nil {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			stream.text(": ping\n\n")
		case <-others:
			sendBridges()
		case <-numbers:
			sendRegion()
		case _, open := <-sub.Wake:
			if !open {
				return
			}
			change := sub.Take()
			sendBridges()
			switch {
			case change.Bridge: // all controls are locked or unlocked with the bridge
				sendBridge()
				last = "" // single rows may have been sent since
				sendRegion()
			case page == pageDevices:
				h.sendRows(stream, change)
			case page == pagePairing && change.Pairing, page == pageMap && change.Map, groups && change.Groups, affected(change.Devices):
				sendRegion()
			}
		}
	}
}

// sendRows sends the changed rows of the device list.
func (h *handler) sendRows(stream *eventStream, change state.Change) {
	for _, id := range change.Devices {
		if device, bridge, ok := h.State.Device(id); ok {
			stream.component("device", deviceRow(h.deviceView(device, bridge)))
		} else {
			stream.event("device-removed", rowID(id))
		}
	}
}
