// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package web serves the pages, the actions and the event stream. It reads
// the state and calls the commands; it never talks to MQTT.
package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/noschvie/tasmota-zigbee-web/internal/auth"
	"github.com/noschvie/tasmota-zigbee-web/internal/commands"
	"github.com/noschvie/tasmota-zigbee-web/internal/knx"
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
	// serviceInterval is how often the service page looks for new numbers.
	serviceInterval = time.Second
	// writeTimeout ends the stream of a browser that no longer reads.
	writeTimeout = 10 * time.Second
	// retryDelay is the reconnect delay the browser is told.
	retryDelay = 3 * time.Second
)

// Commands are the actions of the pages.
type Commands interface {
	Power(id string, power tasmota.Power) error
	Dimmer(id string, percent int) error
	ColorTemperature(id string, mired int) error
	Rename(id, name string) error
	RefreshDevice(id string) error
	Probe(id string) error
	SetLight(id string, light int) error
	ReadAttribute(id string, target tasmota.Target) error
	WriteAttribute(id string, write tasmota.Write) error
	ReadReporting(id string) error
	SetReporting(id string, r tasmota.Reporting) error
	ReadBindings(id string) error
	Bind(id string, b tasmota.Binding) error
	Unbind(id string, b tasmota.Binding) error
	Remove(id string) error
	CreateGroup(id int, name string) error
	RenameGroup(id int, name string) error
	RemoveGroup(id int) error
	GroupPower(id int, power tasmota.Power) error
	GroupDimmer(id, percent int) error
	GroupColorTemperature(id, mired int) error
	AddMembers(id int, devices []string) error
	RemoveMember(id int, device string) error
	StoreScene(id, scene int, name string) error
	RenameScene(id, scene int, name string) error
	RecallScene(id, scene int) error
	RemoveScene(id, scene int) error
	ReadGroups() error
	ReadMap() error
	PermitJoin(open bool) error
	Refresh() error
	Stats() commands.Stats
}

// KNX is the optional link to KNX group addresses.
type KNX interface {
	Status() knx.Status
	Link(id string) knx.LinkStatus
	SetLink(id string, link knx.Link) error
	Datapoints(ctx context.Context, search string) ([]knx.Datapoint, error)
}

// Bridge is a Zigbee bridge. Every page belongs to one.
type Bridge struct {
	// Name is the topic, part of the address of the pages if there are several.
	Name     string
	State    *state.Store
	Commands Commands
	Live     *live.Hub
	// KNX links devices with group addresses; nil without a KNX gateway.
	KNX KNX
}

// Dependencies of the handler.
type Dependencies struct {
	// Bridges are the bridges in the order of the menu, at least one.
	Bridges []Bridge
	// Auth is the sign-in; nil if it is switched off.
	Auth *auth.Service
	// BasePath is the normalised BASE_PATH ("/zigbee", or "" at the root).
	BasePath string
	Version  string
	// Location is the time zone of the pages; nil means UTC.
	Location *time.Location
	Logger   *slog.Logger
}

// handler serves the pages of one bridge; those of the sign-in need none.
type handler struct {
	Dependencies
	Bridge
	assetVersion string
	// csrfToken protects the actions if the sign-in is switched off. Then there
	// are no sessions, so one token applies to all browsers: other sites cannot read it. It
	// changes with every start; open pages get the new one with the snapshot.
	csrfToken string
}

// NewHandler returns the HTTP handler with all routes and security headers.
func NewHandler(deps Dependencies) http.Handler {
	if deps.Location == nil {
		deps.Location = time.UTC
	}
	h := &handler{Dependencies: deps, assetVersion: assetVersion(deps.Version, time.Now()), csrfToken: rand.Text()}
	static, err := fs.Sub(staticFiles, "static")
	if err != nil {
		panic(err)
	}
	// Only what is registered in public is available without a session.
	public := http.NewServeMux()
	public.Handle("GET /static/", http.StripPrefix("/static/", cacheStatic(http.FileServerFS(static))))
	public.HandleFunc("GET /healthz", h.healthz)
	formAction := "'self'"
	if h.Auth != nil {
		h.authRoutes(public)
		// Browsers apply form-action to the redirect after "Sign out" too.
		formAction += " " + h.Auth.ProviderOrigin()
	}
	private := http.NewServeMux()
	public.Handle("/", h.requireSession(private))
	private.HandleFunc("GET "+sessionPath, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	h.mountBridges(private)
	return securityHeaders(withBasePath(h.BasePath, mount(h.BasePath, public, http.HandlerFunc(h.healthz))), formAction)
}

// routes are the pages, actions and the event stream of the bridge.
func (h *handler) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /events", h.events)
	mux.HandleFunc("GET /{$}", h.devices)
	mux.HandleFunc("GET /devices/{device}", h.device)
	mux.HandleFunc("GET /pairing", h.pairing)
	mux.HandleFunc("GET /map", h.networkMap)
	mux.HandleFunc("GET /service", h.service)
	mux.HandleFunc("POST /devices/{device}/power", h.deviceAction(state.Power, func(id string, form url.Values) error {
		power, ok := tasmota.ParsePower(form.Get("power"))
		if !ok {
			return commands.ErrInvalid
		}
		return h.Commands.Power(id, power)
	}))
	mux.HandleFunc("POST /devices/{device}/dimmer", h.deviceAction(state.Dimmer, number(h.Commands.Dimmer)))
	mux.HandleFunc("POST /devices/{device}/color-temperature", h.deviceAction(state.CT, number(h.Commands.ColorTemperature)))
	mux.HandleFunc("POST /devices/{device}/name", h.deviceAction(state.Name, func(id string, form url.Values) error {
		return h.Commands.Rename(id, strings.TrimSpace(form.Get("name")))
	}))
	mux.HandleFunc("POST /devices/{device}/refresh", h.deviceAction(state.Refresh, func(id string, _ url.Values) error {
		return h.Commands.RefreshDevice(id)
	}))
	mux.HandleFunc("POST /devices/{device}/probe", h.deviceAction(state.Probe, func(id string, _ url.Values) error {
		return h.Commands.Probe(id)
	}))
	mux.HandleFunc("POST /devices/{device}/light-type", h.deviceAction(state.Light, number(h.Commands.SetLight)))
	mux.HandleFunc("GET /devices/{device}/attributes/read", h.attributeForm(false))
	mux.HandleFunc("GET /devices/{device}/attributes/write", h.attributeForm(true))
	mux.HandleFunc("POST /devices/{device}/attributes/read", h.deviceAction(state.ReadAttribute, h.readAttribute))
	mux.HandleFunc("POST /devices/{device}/attributes/write", h.deviceAction(state.WriteAttribute, h.writeAttribute))
	mux.HandleFunc("GET /devices/{device}/reporting/edit", h.reportingForm)
	mux.HandleFunc("POST /devices/{device}/reporting/read", h.deviceAction(state.ReadReporting, func(id string, _ url.Values) error {
		return h.Commands.ReadReporting(id)
	}))
	mux.HandleFunc("POST /devices/{device}/reporting", h.deviceAction(state.SetReporting, h.setReporting))
	mux.HandleFunc("GET /devices/{device}/bindings/add", h.bindForm)
	mux.HandleFunc("POST /devices/{device}/bindings/read", h.deviceAction(state.ReadBindings, func(id string, _ url.Values) error {
		return h.Commands.ReadBindings(id)
	}))
	mux.HandleFunc("POST /devices/{device}/bindings", h.deviceAction(state.Bind, h.bind))
	mux.HandleFunc("POST /devices/{device}/bindings/remove", h.deviceAction(state.Unbind, h.unbind))
	mux.HandleFunc("POST /devices/{device}/remove", h.deviceAction(state.Remove, func(id string, _ url.Values) error {
		return h.Commands.Remove(id)
	}))
	h.groupRoutes(mux)
	if h.KNX != nil {
		mux.HandleFunc("GET /devices/{device}/knx", h.knxForm)
		mux.HandleFunc("GET /knx/datapoints", h.knxDatapoints)
		mux.HandleFunc("POST /devices/{device}/knx", h.setKNX)
	}
	mux.HandleFunc("POST /map", h.readMap)
	mux.HandleFunc("POST /pairing", h.permitJoin)
	mux.HandleFunc("POST /refresh", h.refresh)
	return mux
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
	if html := s.render(component); s.err == nil {
		s.event(name, html)
	}
}

func (s *eventStream) render(component templ.Component) string {
	var html strings.Builder
	if err := component.Render(s.ctx, &html); err != nil {
		s.err = errors.Join(s.err, err)
	}
	return html.String()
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
func securityHeaders(next http.Handler, formAction string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; "+
				"connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action "+formAction)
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
	return siteURL(ctx, p+"?v="+url.QueryEscape(version))
}
