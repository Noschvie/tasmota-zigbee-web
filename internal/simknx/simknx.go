// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package simknx is a simulated Semantic KNX Gateway for tests and for
// development without a KNX bus. It follows the source of the gateway, release
// 2026-12-24.
package simknx

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Login of the only OAuth client.
const (
	ClientID     = "sim-client"
	ClientSecret = "sim-secret"
)

// Point is a group address of the ETS project.
type Point struct {
	Address, DPT, Title string
	ID                  string // New sets one if it is empty
	// Seen is true once a telegram has been stored. Until then the gateway
	// does not accept a subscription.
	Seen bool
}

// Write is a value written through the API.
type Write struct{ Address, Value string }

// Gateway is the simulated gateway; it is an http.Handler.
type Gateway struct {
	mux http.ServeMux

	mu       sync.Mutex
	points   []*Point
	scopes   []string // allowed for the client
	life     time.Duration
	failing  bool
	tokens   map[string]token
	clients  map[*client]bool
	writes   []Write
	accepted int // connections so far
}

type token struct {
	scope   string
	expires time.Time
}

type client struct {
	mu       sync.Mutex // for writing
	conn     *websocket.Conn
	followed map[string]bool // by datapoint; Gateway.mu
}

// New returns a gateway with an ETS project.
func New(points ...Point) *Gateway {
	g := &Gateway{scopes: []string{"read", "write"}, life: 24 * time.Minute, tokens: map[string]token{}, clients: map[*client]bool{}}
	for _, point := range points {
		point.ID = cmp.Or(point.ID, id(point.Address))
		g.points = append(g.points, &point)
	}
	g.mux.HandleFunc("POST /oauth/access", g.access)
	g.mux.HandleFunc("GET /api/v2/datapoints", g.lookup)
	g.mux.HandleFunc("PUT /api/v2/datapoints/values", g.write)
	g.mux.HandleFunc("GET /messaging/ws", g.connect)
	return g
}

// ServeHTTP answers a request.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) { g.mux.ServeHTTP(w, r) }

// SetScopes changes what the client may ask for.
func (g *Gateway) SetScopes(scopes ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.scopes = scopes
}

// SetTokenLife changes how long new tokens are valid.
func (g *Gateway) SetTokenLife(life time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.life = life
}

// SetFailing makes writing fail.
func (g *Gateway) SetFailing(failing bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failing = failing
}

// Renumber gives a datapoint another address, as a new import of the ETS
// project does; "" removes it.
func (g *Gateway) Renumber(address, to string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if point := g.find(address); to != "" {
		point.Address = to
	} else {
		g.points = slices.DeleteFunc(g.points, func(p *Point) bool { return p == point })
	}
}

// Restart forgets all tokens and closes all connections.
func (g *Gateway) Restart() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tokens = map[string]token{}
	for c := range g.clients {
		_ = c.conn.Close()
	}
}

// Writes returns what was written through the API.
func (g *Gateway) Writes() []Write {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.writes)
}

// Connections returns how many connections there have been, and how many
// follow an address now.
func (g *Gateway) Connections(address string) (total, following int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	point := g.find(address)
	for c := range g.clients {
		if point != nil && c.followed[point.ID] {
			following++
		}
	}
	return g.accepted, following
}

// Telegram is a value on the bus.
func (g *Gateway) Telegram(address string, value any) { g.TelegramAt(address, value, time.Now()) }

// TelegramAt is a telegram with a time stamp.
func (g *Gateway) TelegramAt(address string, value any, at time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	point := g.find(address)
	if point == nil {
		return // reported by nobody
	}
	point.Seen = true
	data := resource(point)
	data["attributes"] = map[string]any{"value": fmt.Sprint(value), "valueType": "string", "timestamp": at.UTC().Format("2006-01-02T15:04:05.000000Z")}
	for c := range g.clients {
		if c.followed[point.ID] {
			c.send(map[string]any{"type": "update", "data": []any{data}})
		}
	}
}

func (g *Gateway) find(address string) *Point {
	for _, point := range g.points {
		if point.Address == address || point.ID == address {
			return point
		}
	}
	return nil
}

func id(address string) string { return "id-" + strings.ReplaceAll(address, "/", "-") }

func resource(point *Point) map[string]any {
	return map[string]any{"id": point.ID, "type": "datapoint", "attributes": map[string]any{"title": point.Title},
		"meta": map[string]any{"ga": point.Address, "dpt": point.DPT, "datapointId": "GA-" + strings.TrimPrefix(point.ID, "id-")}}
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/vnd.api+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func problem(w http.ResponseWriter, status int, detail string) {
	answer(w, status, map[string]any{"errors": []any{map[string]string{"status": strconv.Itoa(status), "detail": detail}}})
}

func (g *Gateway) access(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	name, secret, _ := r.BasicAuth()
	if name != ClientID || secret != ClientSecret {
		answer(w, 401, map[string]string{"error": "invalid_client", "error_description": "Client authentication failed"})
		return
	}
	scope := r.PostFormValue("scope")
	if r.PostFormValue("grant_type") != "client_credentials" || !slices.Contains(g.scopes, scope) {
		answer(w, 400, map[string]string{"error": "invalid_scope", "error_description": "Requested scope is not allowed for this client"})
		return
	}
	value := fmt.Sprintf("at-%d-%s", len(g.tokens), time.Now().Format(time.RFC3339Nano))
	g.tokens[value] = token{scope, time.Now().Add(g.life)}
	answer(w, 200, map[string]any{"access_token": value, "token_type": "Bearer", "expires_in": g.life.Seconds(), "scope": scope})
}

// allowed checks the token of a request; mu is held.
func (g *Gateway) allowed(w http.ResponseWriter, r *http.Request, scopes ...string) (token, bool) {
	t, ok := g.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	switch {
	case !ok || time.Now().After(t.expires):
		problem(w, 401, "Token is invalid or has expired")
		return t, false
	case !slices.Contains(scopes, t.scope):
		problem(w, 403, "Required scope missing")
		return t, false
	}
	return t, true
}

func (g *Gateway) lookup(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.allowed(w, r, "read"); !ok {
		return
	}
	query := r.URL.Query()
	points := g.points
	if address := cmp.Or(query.Get("filter[ga]"), query.Get("filter[datapointId]")); address != "" {
		points = nil
		if point := g.find(address); point != nil {
			points = []*Point{point}
		}
	}
	size, _ := strconv.Atoi(query.Get("page[size]"))
	if size <= 0 {
		size = 100
	}
	size = min(size, 1000)
	page, _ := strconv.Atoi(query.Get("page[number]")) // from 0
	first := min(max(page, 0)*size, len(points))
	data := []any{}
	for _, point := range points[first:min(first+size, len(points))] {
		data = append(data, resource(point))
	}
	answer(w, 200, map[string]any{"meta": map[string]any{"collection": map[string]int{"number": page, "size": size, "total": len(points)}}, "data": data})
}

func (g *Gateway) write(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.allowed(w, r, "write"); !ok {
		return
	}
	var body struct {
		Data []struct {
			ID, Type   string
			Attributes struct{ Value *string }
		}
	}
	if r.Header.Get("Content-Type") != "application/vnd.api+json" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Data) == 0 {
		problem(w, 400, "Body must contain data[] with datapoint id and attributes.value")
		return
	}
	if g.failing {
		problem(w, 502, "KNX bus is in read-only mode")
		return
	}
	for _, item := range body.Data {
		point := g.find(item.ID)
		if point == nil || item.Type != "datapoint" || item.Attributes.Value == nil {
			problem(w, 404, "Datapoint not found")
			return
		}
		point.Seen = true
		g.writes = append(g.writes, Write{point.Address, *item.Attributes.Value})
	}
	w.WriteHeader(http.StatusNoContent) // subscribers are not told
}

func (g *Gateway) connect(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	t, ok := g.allowed(w, r, "read", "write", "manage")
	g.mu.Unlock()
	if !ok {
		return
	}
	if r.Header.Get("Sec-WebSocket-Protocol") != "gw.knx.org" {
		problem(w, 400, "Header Sec-WebSocket-Protocol must be gw.knx.org.")
		return
	}
	upgrader := websocket.Upgrader{Subprotocols: []string{"gw.knx.org"}}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c := &client{conn: conn, followed: map[string]bool{}}
	c.send(map[string]any{"type": "welcome", "data": map[string]string{"scope": t.scope}})
	g.mu.Lock()
	g.clients[c] = true
	g.accepted++
	g.mu.Unlock()
	expiry := time.AfterFunc(time.Until(t.expires), func() {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4401, "Access token expired"), time.Now().Add(time.Second))
		_ = conn.Close()
	})
	ping := time.NewTicker(30 * time.Second)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-ping.C:
				c.send(map[string]any{"type": "ping"})
			case <-done:
				return
			}
		}
	}()
	defer func() {
		expiry.Stop()
		ping.Stop()
		close(done)
		_ = conn.Close()
		g.mu.Lock()
		delete(g.clients, c)
		g.mu.Unlock()
	}()
	for {
		var message struct {
			Action string
			Items  []struct{ Type, ID string }
		}
		if err := conn.ReadJSON(&message); err != nil {
			return
		}
		if message.Action != "subscribe" || len(message.Items) == 0 {
			c.send(map[string]any{"type": "error", "errors": []any{map[string]string{"status": "422", "detail": "items[] is required for subscribe."}}})
			continue
		}
		subscribed := []any{}
		g.mu.Lock()
		for _, item := range message.Items {
			if point := g.find(item.ID); point != nil && point.Seen && !c.followed[point.ID] {
				c.followed[point.ID] = true
				subscribed = append(subscribed, map[string]string{"id": item.ID, "type": "datapoint"})
			}
		}
		g.mu.Unlock()
		c.send(map[string]any{"type": "subscribed", "data": subscribed})
	}
}

func (c *client) send(message any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(time.Second))
	_ = c.conn.WriteJSON(message)
}
