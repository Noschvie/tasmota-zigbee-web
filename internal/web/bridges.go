// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
)

// Every bridge is a Zigbee network of its own, so the pages show one at a time.
// A single bridge has the addresses "/", "/groups" and so on. Several have
// "/bridges/<topic>/", "/bridges/<topic>/groups", and a tree of all bridges with
// their devices next to the page.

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

// BridgeNode is a bridge in the tree of the bridges and their devices.
type BridgeNode struct {
	Key              string // the topic
	Name, Path       string
	Indicator, Label string // state
	Current          bool   // the page belongs to this bridge
	Devices          []DeviceNode
}

// DeviceNode is a device in the tree.
type DeviceNode struct {
	Name, Path       string // no path while the address is unknown
	Indicator, Label string // whether it is reachable
	Current          bool   // the page is about this device
}

// bridgeTree lists all bridges with their devices; nil if there is only one
// bridge. A bridge leads to the same kind of page as the current one. device is
// the one that the page is about, or "".
func (h *handler) bridgeTree(nav, device string) []BridgeNode {
	if len(h.Bridges) < 2 {
		return nil
	}
	path := "/"
	for _, item := range navItems {
		if item.Key == nav {
			path = item.Path
		}
	}
	var tree []BridgeNode
	names := map[string]int{}
	for _, bridge := range h.Bridges {
		snapshot := bridge.State.Snapshot()
		view := newBridgeView(snapshot.Bridge)
		node := BridgeNode{Key: bridge.Name, Name: view.Name, Path: bridgePath(bridge.Name) + path, Current: bridge.Name == h.Name,
			Indicator: view.BridgeIndicator, Label: view.BridgeLabel}
		if !snapshot.Bridge.BrokerConnected || snapshot.Bridge.BrokerError != "" {
			node.Indicator, node.Label = view.BrokerIndicator, "broker "+view.BrokerLabel
		}
		for _, d := range snapshot.Devices {
			row := h.deviceView(d, snapshot.Bridge)
			item := DeviceNode{Name: row.Label, Indicator: row.StatusIndicator, Label: row.StatusLabel, Current: node.Current && d.ID == device}
			if d.IEEEAddress != "" {
				item.Path = bridgePath(bridge.Name) + row.Path()
			}
			node.Devices = append(node.Devices, item)
		}
		names[node.Name]++
		tree = append(tree, node)
	}
	for i := range tree { // two bridges can have the same device name
		if names[tree[i].Name] > 1 {
			tree[i].Name += " (" + tree[i].Key + ")"
		}
	}
	return tree
}

// currentBridge is the name of the current bridge in the tree.
func currentBridge(tree []BridgeNode) string {
	for _, node := range tree {
		if node.Current {
			return node.Name
		}
	}
	return ""
}

// watchBridges wakes the returned channel when something changes at one of the
// other bridges, until ctx ends. The tree shows them as well.
func (h *handler) watchBridges(ctx context.Context) (<-chan struct{}, error) {
	changed := make(chan struct{}, 1)
	for _, bridge := range h.Bridges {
		if bridge.Name == h.Name {
			continue
		}
		sub, err := bridge.Live.Subscribe()
		if err != nil {
			return nil, err
		}
		go func() {
			defer sub.Unsubscribe()
			for {
				select {
				case <-ctx.Done():
					return
				case _, open := <-sub.Wake:
					if !open {
						return
					}
					sub.Take()
					select {
					case changed <- struct{}{}:
					default: // already signalled
					}
				}
			}
		}()
	}
	return changed, nil
}
