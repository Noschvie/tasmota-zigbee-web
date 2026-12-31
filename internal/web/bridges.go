// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"strings"
)

// Every bridge is a Zigbee network of its own, so the pages show one at a time.
// A single bridge has the addresses "/", "/groups" and so on. Several have
// "/bridges/<topic>/", "/bridges/<topic>/groups", and a menu to change between
// them.

type bridgePathKey struct{}

// bridgePathFrom returns the path of the current bridge, "" if it is the only one.
func bridgePathFrom(ctx context.Context) string {
	path, _ := ctx.Value(bridgePathKey{}).(string)
	return path
}

func bridgePath(name string) string { return "/bridges/" + url.PathEscape(name) }

// mountBridges adds the routes of all bridges.
func (h *handler) mountBridges(mux *http.ServeMux) {
	bridges := map[string]http.Handler{}
	for _, bridge := range h.Bridges {
		own := *h
		own.Bridge = bridge
		bridges[bridge.Name] = own.routes()
	}
	if len(h.Bridges) == 1 {
		mux.Handle("/", bridges[h.Bridges[0].Name])
		return
	}
	mux.HandleFunc("/bridges/{bridge}/", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("bridge")
		pages := bridges[name]
		if pages == nil {
			http.NotFound(w, r)
			return
		}
		r = r.Clone(context.WithValue(r.Context(), bridgePathKey{}, bridgePath(name)))
		r.URL.Path, r.URL.RawPath = withoutBridge(r.URL.Path), withoutBridge(r.URL.RawPath)
		pages.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /bridges/{bridge}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, string(siteURL(r.Context(), bridgePath(r.PathValue("bridge"))+"/")), http.StatusFound)
	})
	// The start page, and bookmarks from the time with only one bridge.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet { // an action must not reach another bridge
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, string(siteURL(r.Context(), bridgePath(h.Bridges[0].Name)+r.URL.RequestURI())), http.StatusFound)
	})
}

// withoutBridge cuts "/bridges/<topic>" off a path; "" stays.
func withoutBridge(path string) string {
	parts := strings.SplitN(path, "/", 4)
	if len(parts) < 4 {
		return ""
	}
	return "/" + parts[3]
}

// BridgeLink is an entry of the menu with the bridges.
type BridgeLink struct {
	Name, Path       string
	Indicator, Label string // state
	Current          bool
}

// bridgeLinks leads to the same kind of page of every bridge; nil if there is
// only one bridge.
func (h *handler) bridgeLinks(nav string) []BridgeLink {
	if len(h.Bridges) < 2 {
		return nil
	}
	path := "/"
	for _, item := range navItems {
		if item.Key == nav {
			path = item.Path
		}
	}
	var links []BridgeLink
	for _, bridge := range h.Bridges {
		current := bridge.State.Bridge()
		view := newBridgeView(current)
		link := BridgeLink{Name: view.Name, Path: bridgePath(bridge.Name) + path, Current: bridge.Name == h.Name,
			Indicator: view.BridgeIndicator, Label: view.BridgeLabel}
		if !current.BrokerConnected || current.BrokerError != "" {
			link.Indicator, link.Label = view.BrokerIndicator, "broker "+view.BrokerLabel
		}
		links = append(links, link)
	}
	// Two bridges can have the same device name.
	for i := range links {
		for j := range links {
			if i != j && links[i].Name == cmp.Or(h.Bridges[j].State.Bridge().DeviceName, h.Bridges[j].Name) {
				links[i].Name += " (" + h.Bridges[i].Name + ")"
				break
			}
		}
	}
	return links
}

// currentBridge is the name of the current bridge in the menu.
func currentBridge(links []BridgeLink) string {
	for _, link := range links {
		if link.Current {
			return link.Name
		}
	}
	return ""
}
