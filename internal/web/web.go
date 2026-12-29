// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package web serves the pages, the actions and the event stream. It reads
// the state and calls the commands; it never talks to MQTT.
package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/noschvie/tasmota-zigbee-web/internal/commands"
	"github.com/noschvie/tasmota-zigbee-web/internal/live"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

//go:generate go run github.com/a-h/templ/cmd/templ@v0.3.1118 generate

//go:embed static/*
var staticFiles embed.FS

const (
	// heartbeat keeps proxies from closing an idle event stream.
	heartbeat = 15 * time.Second
	// writeTimeout ends the stream of a browser that no longer reads.
	writeTimeout = 10 * time.Second
	// retryDelay is the reconnect delay the browser is told.
	retryDelay = 3 * time.Second
)

// Commands are the actions of the pages.
type Commands interface {
	Power(id string, power tasmota.Power) error
}

// Dependencies of the handler.
type Dependencies struct {
	State    *state.Store
	Commands Commands
	Live     *live.Hub
	// BasePath is the normalised BASE_PATH ("/zigbee", or "" at the root).
	BasePath string
	Version  string
	Logger   *slog.Logger
}

type handler struct {
	Dependencies
	assetVersion string
	// csrfToken protects the actions. Without sign-in there are no sessions,
	// so one token applies to all browsers: other sites cannot read it. It
	// changes with every start; open pages get the new one with the snapshot.
	csrfToken string
}

// NewHandler returns the HTTP handler with all routes and security headers.
func NewHandler(deps Dependencies) http.Handler {
	h := &handler{Dependencies: deps, assetVersion: assetVersion(deps.Version, time.Now()), csrfToken: rand.Text()}
	static, err := fs.Sub(staticFiles, "static")
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.StripPrefix("/static/", cacheStatic(http.FileServerFS(static))))
	mux.HandleFunc("GET /healthz", h.healthz)
	mux.HandleFunc("GET /{$}", h.devices)
	mux.HandleFunc("GET /events", h.events)
	mux.HandleFunc("POST /devices/{device}/power", h.power)
	return securityHeaders(withBasePath(h.BasePath, mount(h.BasePath, mux, http.HandlerFunc(h.healthz))))
}

func (h *handler) devicesView() DevicesView {
	snapshot := h.State.Snapshot()
	view := DevicesView{Bridge: newBridgeView(snapshot.Bridge)}
	for _, device := range snapshot.Devices {
		view.Devices = append(view.Devices, h.deviceView(device, snapshot.Bridge))
	}
	return view
}

func (h *handler) devices(w http.ResponseWriter, r *http.Request) {
	meta := PageMeta{Title: "Devices", Nav: "devices", Version: h.Version, AssetVersion: h.assetVersion}
	h.render(w, r, http.StatusOK, DevicesPage(meta, h.devicesView()))
}

// power switches a device. Every answer is a table row for htmx: the device
// with its running command (202), or with the reason why nothing was sent.
func (h *handler) power(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("device")
	if !tasmota.ValidIEEE(id) {
		h.row(w, r, http.StatusBadRequest, id, "")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		h.row(w, r, http.StatusBadRequest, id, "Invalid request.")
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.PostForm.Get("csrf_token")), []byte(h.csrfToken)) != 1 {
		h.row(w, r, http.StatusForbidden, id, "The page was out of date. Try again.")
		return
	}
	power, ok := tasmota.ParsePower(r.PostForm.Get("power"))
	if !ok {
		h.row(w, r, http.StatusBadRequest, id, "Invalid value.")
		return
	}
	switch err := h.Commands.Power(id, power); {
	case err == nil:
		h.row(w, r, http.StatusAccepted, id, "")
	case errors.Is(err, commands.ErrUnknownDevice):
		h.row(w, r, http.StatusNotFound, id, "")
	case errors.Is(err, commands.ErrBusy), errors.Is(err, commands.ErrIncomplete):
		h.row(w, r, http.StatusConflict, id, "")
	case errors.Is(err, commands.ErrUnavailable):
		h.row(w, r, http.StatusServiceUnavailable, id, "The bridge is not available.")
	default: // queue full: the state of the device has the reason
		h.row(w, r, http.StatusServiceUnavailable, id, "")
	}
}

// row answers with the current row of a device; problem replaces its message.
func (h *handler) row(w http.ResponseWriter, r *http.Request, status int, id, problem string) {
	device, bridge, ok := h.State.Device(id)
	if !ok {
		if status != http.StatusBadRequest {
			status = http.StatusNotFound
		}
		h.render(w, r, status, missingRow())
		return
	}
	view := h.deviceView(device, bridge)
	if problem != "" {
		view.Error = problem
	}
	h.render(w, r, status, deviceRow(view))
}

// events is the event stream. It starts with a snapshot, so a page is up to
// date after every reconnect; afterwards it sends the current state of what
// has changed.
func (h *handler) events(w http.ResponseWriter, r *http.Request) {
	// Subscribe before the snapshot, so that no change is lost in between.
	sub, err := h.Live.Subscribe()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	defer sub.Unsubscribe()

	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Accel-Buffering", "no") // nginx: do not buffer the stream
	stream := &eventStream{w: w, rc: http.NewResponseController(w), ctx: r.Context()}

	stream.text(fmt.Sprintf("retry: %d\n\n", retryDelay.Milliseconds()))
	h.sendAll(stream)
	ticker := time.NewTicker(heartbeat)
	defer ticker.Stop()
	for stream.flush() == nil {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			stream.text(": ping\n\n")
		case _, open := <-sub.Wake:
			if !open {
				return
			}
			change := sub.Take()
			if change.Bridge {
				h.sendAll(stream) // all rows are locked or unlocked with the bridge
				continue
			}
			for _, id := range change.Devices {
				if device, bridge, ok := h.State.Device(id); ok {
					stream.component("device", deviceRow(h.deviceView(device, bridge)))
				} else {
					stream.event("device-removed", rowID(id))
				}
			}
		}
	}
}

func (h *handler) sendAll(stream *eventStream) {
	view := h.devicesView()
	stream.component("bridge", statusSegments(view.Bridge))
	stream.component("snapshot", devicesLive(view))
}

// eventStream collects server-sent events and writes them with flush. The
// first error is kept and returned by flush.
type eventStream struct {
	w   http.ResponseWriter
	rc  *http.ResponseController
	ctx context.Context
	buf bytes.Buffer
	err error
}

func (s *eventStream) text(text string) { s.buf.WriteString(text) }

func (s *eventStream) event(name, data string) {
	s.text("event: " + name + "\n")
	// A data field ends at a line break; several lines are joined by the browser.
	for line := range strings.SplitSeq(strings.ReplaceAll(data, "\r", ""), "\n") {
		s.text("data: " + line + "\n")
	}
	s.text("\n")
}

func (s *eventStream) component(name string, component templ.Component) {
	var html strings.Builder
	if err := component.Render(s.ctx, &html); err != nil {
		s.err = errors.Join(s.err, err)
		return
	}
	s.event(name, html.String())
}

func (s *eventStream) flush() error {
	if s.err != nil {
		return s.err
	}
	// Replaces the write timeout of the server, which would end the stream.
	if err := s.rc.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	if _, err := s.buf.WriteTo(s.w); err != nil {
		return err
	}
	return s.rc.Flush()
}

// healthz says that the process runs; it stays ok without the broker.
func (h *handler) healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "version": h.Version})
}

func (h *handler) render(w http.ResponseWriter, r *http.Request, status int, component templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := component.Render(r.Context(), w); err != nil {
		h.Logger.Error("render failed", "path", r.URL.Path, "error", err.Error())
	}
}

// securityHeaders, cacheStatic and assetVersion are taken from the Phylax
// Syslog Viewer (viewer/internal/web/web.go, commit cf5f0f3).

// securityHeaders sets a strict Content Security Policy (no inline scripts or
// styles; htmx indicator styles are disabled in the htmx-config meta tag) and
// the usual hardening headers.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; "+
				"connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "same-origin")
		header.Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

// cacheStatic lets browsers cache static files. URLs with the asset version
// change with every release, so they are cached for a year; other URLs, e.g.
// the fonts referenced by app.css, for an hour.
func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("v") != "" {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=3600")
		}
		next.ServeHTTP(w, r)
	})
}

// assetVersion is the release version for release builds (they start with
// the date, e.g. "2026.12.02.1"). Development builds change without a new
// version, so they use the start time instead.
func assetVersion(version string, start time.Time) string {
	if version != "" && version[0] >= '0' && version[0] <= '9' {
		return version
	}
	return strconv.FormatInt(start.Unix(), 36)
}

// assetURL returns the URL of a static file with the asset version as query,
// so browsers load the new file after an update instead of the cached one.
func assetURL(ctx context.Context, version, p string) templ.SafeURL {
	return appURL(ctx, p+"?v="+url.QueryEscape(version))
}
