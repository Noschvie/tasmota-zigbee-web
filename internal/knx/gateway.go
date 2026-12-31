// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package knx

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/noschvie/tasmota-zigbee-web/internal/config"
)

const (
	apiPath       = "/api/v2"
	subprotocol   = "gw.knx.org"
	mediaType     = "application/vnd.api+json"
	maxAnswer     = 1 << 20
	requestLimit  = 10 * time.Second
	tokenReserve  = 30 * time.Second // a token is not used for the rest of its life
	defaultExpiry = 1440 * time.Second
	// silence ends a connection: the gateway sends something every 30 seconds.
	silence = 75 * time.Second
)

// Scopes of the gateway.
const (
	scopeRead  = "read"
	scopeWrite = "write"
	// scopeManage opens the WebSocket of gateways older than 2026-12-24.
	scopeManage = "manage"
)

// errNoAddress means that the gateway does not know a group address.
var errNoAddress = errors.New("the gateway does not know this group address: it is missing in its ETS project")

// errNoDatapoint means that a datapoint has gone. Its address is not used
// instead: it may belong to something else by now.
var errNoDatapoint = errors.New("the datapoint is gone from the ETS project of the gateway: choose the group address again")

// statusError is an answer of the gateway that is not a success.
type statusError struct {
	status int
	detail string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("the gateway answered %d %s", e.status, cmp.Or(e.detail, http.StatusText(e.status)))
}

func hasStatus(err error, status int) bool {
	var e *statusError
	return errors.As(err, &e) && e.status == status
}

type token struct {
	value   string
	expires time.Time
}

// client talks to the gateway.
type client struct {
	config.KNXConfig
	http   *http.Client
	dialer *websocket.Dialer

	mu     sync.Mutex
	tokens map[string]token // by scope
}

func newClient(cfg config.KNXConfig) *client {
	return &client{KNXConfig: cfg,
		http: &http.Client{Timeout: requestLimit,
			// A redirect could send the credentials somewhere else.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		dialer: &websocket.Dialer{Proxy: http.ProxyFromEnvironment, HandshakeTimeout: requestLimit, Subprotocols: []string{subprotocol}},
		tokens: map[string]token{}}
}

// token returns an access token for one scope. fresh asks for a new one.
func (c *client) token(ctx context.Context, scope string, fresh bool) (token, error) {
	c.mu.Lock()
	known := c.tokens[scope]
	c.mu.Unlock()
	if !fresh && time.Until(known.expires) > tokenReserve {
		return known, nil
	}
	form := url.Values{"grant_type": {"client_credentials"}, "scope": {scope}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL.JoinPath("oauth/access").String(), strings.NewReader(form.Encode()))
	if err != nil {
		return token{}, err
	}
	request.SetBasicAuth(c.ClientID, c.ClientSecret)
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var answer struct {
		AccessToken string  `json:"access_token"`
		ExpiresIn   float64 `json:"expires_in"`
	}
	err = c.do(request, &answer)
	switch {
	case hasStatus(err, http.StatusUnauthorized):
		return token{}, errors.New("the gateway does not accept KNX_CLIENT_ID and KNX_CLIENT_SECRET")
	case hasStatus(err, http.StatusBadRequest) && strings.Contains(err.Error(), "invalid_scope"):
		return token{}, fmt.Errorf("the OAuth client may not use the scope %q: add it to allowedScopes in the gateway", scope)
	case err != nil:
		return token{}, err
	case answer.AccessToken == "":
		return token{}, errors.New("the gateway sent no access token")
	}
	life := time.Duration(answer.ExpiresIn * float64(time.Second))
	if life <= 0 {
		life = defaultExpiry
	}
	known = token{answer.AccessToken, time.Now().Add(life)}
	c.mu.Lock()
	c.tokens[scope] = known
	c.mu.Unlock()
	return known, nil
}

// do sends a request and decodes the answer into target, unless it is nil.
func (c *client) do(request *http.Request, target any) error {
	response, err := c.http.Do(request)
	if err != nil {
		var e *url.Error
		if errors.As(err, &e) { // without the address, which only repeats the configuration
			err = e.Err
		}
		return fmt.Errorf("the gateway cannot be reached: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxAnswer))
	if err != nil {
		return fmt.Errorf("the answer of the gateway is incomplete: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return &statusError{response.StatusCode, problemText(body)}
	}
	if target == nil {
		return nil
	}
	if err := json.Unmarshal(body, target); err != nil {
		return errors.New("the gateway sent an unexpected answer: check KNX_GATEWAY_URL")
	}
	return nil
}

// apiError is an error in answers and messages of the gateway.
type apiError struct {
	Status string `json:"status"`
	Detail string `json:"detail"`
}

func problemText(body []byte) string {
	var answer struct {
		Error       string     `json:"error"`
		Description string     `json:"error_description"`
		Errors      []apiError `json:"errors"`
	}
	_ = json.Unmarshal(body, &answer)
	if len(answer.Errors) > 0 {
		return answer.Errors[0].Detail
	}
	return strings.TrimSpace(answer.Error + " " + answer.Description)
}

// api calls the REST API, once more with a new token if the gateway has
// forgotten the old one: it keeps them in memory only.
func (c *client) api(ctx context.Context, method, path string, query url.Values, scope string, body []byte, target any) error {
	for fresh := false; ; fresh = true {
		t, err := c.token(ctx, scope, fresh)
		if err != nil {
			return err
		}
		address := c.URL.JoinPath(apiPath, path)
		address.RawQuery = query.Encode()
		request, err := http.NewRequestWithContext(ctx, method, address.String(), bytes.NewReader(body))
		if err != nil {
			return err
		}
		request.Header.Set("Authorization", "Bearer "+t.value)
		request.Header.Set("Accept", mediaType)
		if body != nil {
			request.Header.Set("Content-Type", mediaType)
		}
		if err = c.do(request, target); fresh || !hasStatus(err, http.StatusUnauthorized) {
			return err
		}
	}
}

// datapoint is a group address as the gateway knows it.
type datapoint struct {
	ID         string `json:"id"`
	Attributes struct {
		Title string `json:"title"`
	} `json:"attributes"`
	Meta struct {
		ETS string `json:"datapointId"`
		GA  string `json:"ga"`
		DPT string `json:"dpt"`
	} `json:"meta"`
}

// lookup asks for the datapoint of a reference, or for the one with its
// address if the datapoint is not known yet.
func (c *client) lookup(ctx context.Context, ref Ref) (datapoint, error) {
	query, missing := url.Values{"filter[ga]": {ref.Address}}, errNoAddress
	if ref.Datapoint != "" {
		query, missing = url.Values{"filter[datapointId]": {ref.Datapoint}}, errNoDatapoint
	}
	var answer struct {
		Data []datapoint `json:"data"`
	}
	if err := c.api(ctx, http.MethodGet, "datapoints", query, scopeRead, nil, &answer); err != nil {
		return datapoint{}, err
	}
	for _, point := range answer.Data {
		if point.ID == "" || ref.Datapoint != "" && point.ID != ref.Datapoint || ref.Datapoint == "" && point.Meta.GA != ref.Address {
			continue
		}
		address, err := parseAddress(point.Meta.GA)
		if err != nil || address == "" {
			break
		}
		point.Meta.GA = address
		return point, nil
	}
	return datapoint{}, missing
}

// write sends a value to the bus. It uses the list endpoint: the one for a
// single group address only knows those that already had a telegram.
func (c *client) write(ctx context.Context, id, value string) error {
	body, err := json.Marshal(map[string]any{"data": []any{map[string]any{
		"id": id, "type": "datapoint", "attributes": map[string]string{"value": value}}}})
	if err != nil {
		return err
	}
	return c.api(ctx, http.MethodPut, "datapoints/values", nil, scopeWrite, body, nil)
}

// telegram is a value from the bus. The gateway sends every value as text,
// also objects, which are JSON then.
type telegram struct {
	datapoint, address, value, dpt string
	stamp                          string // when the gateway received it
}

// session is one WebSocket connection.
type session struct {
	conn     *websocket.Conn
	expires  time.Time
	done     chan struct{}     // closed at the end of the connection
	replies  chan sessionReply // to a subscription
	err      error             // valid once done is closed
	followed map[string]bool   // subscribed datapoints; used by listen only
	receive  func(telegram)    // called for every telegram
}

type sessionReply struct {
	ids []string
	err error
}

// connect opens a connection with a token of its own, which lasts longer than
// that of the connection before.
func (c *client) connect(ctx context.Context, receive func(telegram)) (*session, error) {
	s, err := c.dial(ctx, scopeRead, receive)
	if hasStatus(err, http.StatusForbidden) {
		s, err = c.dial(ctx, scopeManage, receive)
	}
	return s, err
}

func (c *client) dial(ctx context.Context, scope string, receive func(telegram)) (*session, error) {
	t, err := c.token(ctx, scope, true)
	if err != nil {
		return nil, err
	}
	address := c.URL.JoinPath("messaging/ws")
	address.Scheme = map[string]string{"http": "ws", "https": "wss"}[address.Scheme]
	conn, response, err := c.dialer.DialContext(ctx, address.String(), http.Header{"Authorization": {"Bearer " + t.value}})
	if err != nil {
		if errors.Is(err, websocket.ErrBadHandshake) && response != nil {
			return nil, &statusError{status: response.StatusCode, detail: "to the WebSocket connection"}
		}
		return nil, fmt.Errorf("the WebSocket of the gateway cannot be reached: %w", err)
	}
	conn.SetReadLimit(maxAnswer)
	s := &session{conn: conn, expires: t.expires, done: make(chan struct{}), replies: make(chan sessionReply, 1),
		followed: map[string]bool{}, receive: receive}
	go s.read()
	return s, nil
}

func (s *session) read() {
	defer close(s.done)
	defer s.conn.Close()
	for {
		_ = s.conn.SetReadDeadline(time.Now().Add(silence))
		_, data, err := s.conn.ReadMessage()
		if err != nil {
			s.err = fmt.Errorf("the connection to the gateway has ended: %w", err)
			return
		}
		var message struct {
			Type   string          `json:"type"`
			Data   json.RawMessage `json:"data"`
			Errors []apiError      `json:"errors"`
		}
		if json.Unmarshal(data, &message) != nil {
			continue
		}
		switch message.Type {
		case "update":
			var updates []struct {
				ID         string `json:"id"`
				Attributes struct {
					Value     any    `json:"value"`
					Timestamp string `json:"timestamp"`
				} `json:"attributes"`
				Meta struct {
					ETS string `json:"datapointId"`
					GA  string `json:"ga"`
					DPT string `json:"dpt"`
				} `json:"meta"`
			}
			if json.Unmarshal(message.Data, &updates) != nil {
				continue
			}
			for _, u := range updates {
				s.receive(telegram{u.ID, u.Meta.GA, fmt.Sprint(u.Attributes.Value), u.Meta.DPT, u.Attributes.Timestamp})
			}
		case "subscribed":
			var points []datapoint
			_ = json.Unmarshal(message.Data, &points)
			reply := sessionReply{}
			for _, point := range points {
				reply.ids = append(reply.ids, point.ID)
			}
			s.reply(reply)
		case "error":
			text := "unknown error"
			if len(message.Errors) > 0 {
				text = message.Errors[0].Detail
			}
			s.reply(sessionReply{err: errors.New("the gateway refused the subscription: " + text)})
		}
	}
}

func (s *session) reply(r sessionReply) {
	select {
	case s.replies <- r:
	default: // nobody has asked
	}
}

// subscribe follows more datapoints. The gateway leaves out those that had no
// telegram yet; they have to be tried again.
func (s *session) subscribe(ctx context.Context, ids []string) error {
	items := make([]map[string]string, 0, len(ids))
	for _, id := range ids {
		items = append(items, map[string]string{"type": "datapoint", "id": id})
	}
	select {
	case <-s.replies: // late answer to an earlier subscription
	default:
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(requestLimit))
	if err := s.conn.WriteJSON(map[string]any{"action": "subscribe", "items": items}); err != nil {
		return fmt.Errorf("the connection to the gateway has ended: %w", err)
	}
	timer := time.NewTimer(requestLimit)
	defer timer.Stop()
	select {
	case r := <-s.replies:
		for _, id := range r.ids {
			s.followed[id] = true
		}
		return r.err
	case <-s.done:
		return s.err
	case <-timer.C:
		return errors.New("the gateway did not confirm the subscription")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *session) close() {
	_ = s.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	_ = s.conn.Close()
	<-s.done
}
