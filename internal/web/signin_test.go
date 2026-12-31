// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bufio"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/auth"
	"github.com/noschvie/tasmota-zigbee-web/internal/config"
	"github.com/noschvie/tasmota-zigbee-web/internal/live"
	"github.com/noschvie/tasmota-zigbee-web/internal/simkeycloak"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// site is the application with sign-in below /zigbee, and its Keycloak.
type site struct {
	url, keycloak string
	commands      *fakeCommands
	store         *state.Store
}

func signInSite(t *testing.T) site {
	t.Helper()
	server := func() *httptest.Server {
		s := httptest.NewServer(nil)
		t.Cleanup(s.Close)
		return s
	}
	keycloak, app := server(), server()
	admin := []string{simkeycloak.Role}
	realm := simkeycloak.New(keycloak.URL, map[string]simkeycloak.User{
		"alice": {Roles: admin}, "bob": {Roles: []string{"other"}},
		"replay": {Roles: admin, Nonce: "old"}, "foreign": {Roles: admin, AuthorizedParty: "other-client"},
	})
	keycloak.Config.Handler = realm
	hub := live.NewHub()
	store := state.New("bridge", nil, nil, hub.Publish)
	store.UpdateBridge(func(b *state.Bridge) { b.BrokerConnected, b.Presence, b.Ready = true, state.Online, true })
	store.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", IEEEAddress: lamp, Name: "Lamp", Power: ptr(true)})
	commands := &fakeCommands{}
	app.Config.Handler = NewHandler(Dependencies{Bridges: []Bridge{{State: store, Commands: commands, Live: hub}}, BasePath: "/zigbee", Version: "test",
		Logger: slog.New(slog.DiscardHandler), Auth: auth.New(config.OIDCConfig{
			IssuerURL: realm.Issuer, ClientID: simkeycloak.ClientID, ClientSecret: simkeycloak.ClientSecret,
			CallbackURL: app.URL + "/zigbee/auth/callback", RequiredRole: simkeycloak.Role, BasePath: "/zigbee",
		})})
	return site{app.URL + "/zigbee", keycloak.URL, commands, store}
}

// browser keeps cookies and does not follow redirects.
func browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func fetch(t *testing.T, client *http.Client, method, target string, form url.Values, header ...string) (*http.Response, string) {
	t.Helper()
	r, err := http.NewRequest(method, target, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for _, name := range header {
		r.Header.Set(name, "true")
	}
	response, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response, string(body)
}

// callbackURL goes to Keycloak and signs in there as user.
func callbackURL(t *testing.T, s site, client *http.Client, user, next string) string {
	t.Helper()
	login, _ := fetch(t, client, "GET", s.url+"/auth/login?"+url.Values{"next": {next}}.Encode(), nil)
	keycloak, _ := fetch(t, client, "GET", login.Header.Get("Location")+"&user="+user, nil)
	if keycloak.StatusCode != http.StatusFound {
		t.Fatalf("login %d, Keycloak %d", login.StatusCode, keycloak.StatusCode)
	}
	return keycloak.Header.Get("Location")
}

func signIn(t *testing.T, s site, client *http.Client, user, next string) *http.Response {
	t.Helper()
	response, _ := fetch(t, client, "GET", callbackURL(t, s, client, user, next), nil)
	return response
}

// protected are all kinds of requests.
var protected = [][2]string{
	{"GET", "/"}, {"GET", "/devices/" + lamp}, {"GET", "/groups"}, {"GET", "/map"}, {"GET", "/pairing"}, {"GET", "/service"},
	{"GET", "/events?page=devices"}, {"GET", "/knx/datapoints"}, {"GET", sessionPath}, {"GET", "/devices/" + lamp + "/attributes/read"},
	{"POST", "/devices/" + lamp + "/power"}, {"POST", "/devices/" + lamp + "/remove"}, {"POST", "/groups"}, {"POST", "/pairing"}, {"POST", "/refresh"},
}

func TestNothingWithoutTheRole(t *testing.T) {
	s := signInSite(t)
	stranger, bob := browser(), browser()
	signIn(t, s, bob, "bob", "/")
	for _, user := range []struct {
		name   string
		client *http.Client
		status int
	}{{"stranger", stranger, 401}, {"bob", bob, 403}} {
		for _, request := range protected {
			for _, header := range []string{"Accept", "HX-Request"} {
				form := url.Values{"csrf_token": {""}, "power": {"on"}, "pairing": {"open"}}
				if request[0] == "GET" {
					form = nil
				}
				response, body := fetch(t, user.client, request[0], s.url+request[1], form, header)
				if response.StatusCode != user.status || strings.Contains(body, "Lamp") || strings.Contains(body, "status-segment") {
					t.Errorf("%s %v: %d %s", user.name, request, response.StatusCode, body)
				}
				if refresh := response.Header.Get("HX-Refresh"); (refresh == "true") != (header == "HX-Request") {
					t.Errorf("%s %v: HX-Refresh = %q", user.name, request, refresh)
				}
			}
		}
	}
	if len(s.commands.calls) > 0 {
		t.Errorf("commands: %v", s.commands.calls)
	}
	_, page := fetch(t, stranger, "GET", s.url+"/devices/"+lamp, nil)
	if !strings.Contains(page, `href="/zigbee/auth/login?next=%2Fdevices%2F`+lamp) || strings.Contains(page, "data-events") {
		t.Errorf("sign-in page: %s", page)
	}
	if _, page := fetch(t, bob, "GET", s.url+"/", nil); !strings.Contains(page, "bob has no access") || !strings.Contains(page, "Sign out") {
		t.Errorf("page without the role: %s", page)
	}
	for _, path := range []string{"/healthz", "/static/app.css"} {
		if response, _ := fetch(t, stranger, "GET", s.url+path, nil); response.StatusCode != 200 {
			t.Errorf("%s: %d", path, response.StatusCode)
		}
	}
}

func TestSignInAndOut(t *testing.T) {
	s := signInSite(t)
	alice := browser()
	response := signIn(t, s, alice, "alice", "/devices/"+lamp)
	if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/zigbee/devices/"+lamp {
		t.Fatalf("callback: %d to %q", response.StatusCode, response.Header.Get("Location"))
	}
	for _, cookie := range response.Cookies() {
		if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || !strings.HasPrefix(cookie.Path, "/zigbee") {
			t.Errorf("cookie = %+v", cookie)
		}
	}
	response, page := fetch(t, alice, "GET", s.url+"/", nil)
	if response.StatusCode != 200 || !strings.Contains(page, "Lamp") || !strings.Contains(page, "alice") || strings.Contains(page, "No sign-in") {
		t.Errorf("page: %d %s", response.StatusCode, page)
	}
	if csp := response.Header.Get("Content-Security-Policy"); !strings.HasSuffix(csp, "form-action 'self' "+s.keycloak) {
		t.Errorf("CSP = %s", csp)
	}

	// The token belongs to the session: that of another one does not count.
	other := browser()
	signIn(t, s, other, "alice", "/")
	_, otherPage := fetch(t, other, "GET", s.url+"/", nil)
	power := s.url + "/devices/" + lamp + "/power"
	if response, _ := fetch(t, alice, "POST", power, url.Values{"csrf_token": {token(t, otherPage)}, "power": {"off"}}); response.StatusCode != 403 {
		t.Errorf("token of another session: %d", response.StatusCode)
	}
	csrf := token(t, page)
	if response, _ := fetch(t, alice, "POST", power, url.Values{"csrf_token": {csrf}, "power": {"off"}}); response.StatusCode != 202 || len(s.commands.calls) != 1 {
		t.Errorf("switch: %d, %v", response.StatusCode, s.commands.calls)
	}

	if response, _ := fetch(t, alice, "POST", s.url+"/auth/logout", url.Values{"csrf_token": {"forged"}}); response.StatusCode != 403 {
		t.Errorf("forged sign-out: %d", response.StatusCode)
	}
	response, _ = fetch(t, alice, "POST", s.url+"/auth/logout", url.Values{"csrf_token": {csrf}})
	end, _ := url.Parse(response.Header.Get("Location"))
	if response.StatusCode != http.StatusSeeOther || !strings.HasPrefix(end.String(), s.keycloak) || end.Query().Get("id_token_hint") == "" ||
		end.Query().Get("post_logout_redirect_uri") != s.url+"/" {
		t.Errorf("sign-out: %d to %s", response.StatusCode, end)
	}
	if response, _ := fetch(t, alice, "GET", s.url+"/", nil); response.StatusCode != 401 {
		t.Errorf("after the sign-out: %d", response.StatusCode)
	}
}

func TestRefusedSignIn(t *testing.T) {
	s := signInSite(t)
	for _, user := range []string{"replay", "foreign"} {
		client := browser()
		response := signIn(t, s, client, user, "/")
		if after, _ := fetch(t, client, "GET", s.url+"/", nil); response.StatusCode != 401 || after.StatusCode != 401 {
			t.Errorf("%s: callback %d, page %d", user, response.StatusCode, after.StatusCode)
		}
	}
	// Somebody else's callback link, and a second use of a link.
	victim, attacker := browser(), browser()
	link := callbackURL(t, s, attacker, "alice", "/")
	if response, body := fetch(t, victim, "GET", link, nil); response.StatusCode != 400 || !strings.Contains(body, "another browser") {
		t.Errorf("foreign link: %d", response.StatusCode)
	}
	fetch(t, attacker, "GET", link, nil)
	if response, _ := fetch(t, attacker, "GET", link, nil); response.StatusCode != 400 {
		t.Errorf("used link: %d", response.StatusCode)
	}
	if response, body := fetch(t, victim, "GET", s.url+"/auth/callback?error=access_denied", nil); response.StatusCode != 401 || !strings.Contains(body, "access_denied") {
		t.Errorf("refused by Keycloak: %d", response.StatusCode)
	}
}

// An open page gets nothing more after the sign-out.
func TestEventsEndWithTheSession(t *testing.T) {
	s := signInSite(t)
	alice := browser()
	signIn(t, s, alice, "alice", "/")
	response, err := alice.Get(s.url + "/events?page=devices")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	stream := bufio.NewReader(response.Body)
	var csrf string
	for csrf == "" {
		line, err := stream.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(line, "data-csrf") {
			csrf = token(t, line)
		}
	}
	fetch(t, alice, "POST", s.url+"/auth/logout", url.Values{"csrf_token": {csrf}})
	s.store.Report(tasmota.DeviceReport{ShortAddress: "0xE1A7", Power: ptr(false)})
	timeout := time.AfterFunc(5*time.Second, func() { response.Body.Close() })
	defer timeout.Stop()
	if rest, err := io.ReadAll(stream); err != nil || strings.Contains(string(rest), "event: device") {
		t.Errorf("after the sign-out: %v, %s", err, rest)
	}
}

func TestKeycloakNotReachable(t *testing.T) {
	handler := NewHandler(Dependencies{Logger: slog.New(slog.DiscardHandler), Bridges: []Bridge{{Commands: &fakeCommands{}}}, Auth: auth.New(config.OIDCConfig{
		IssuerURL: "http://127.0.0.1:1/realms/x", ClientID: "c", ClientSecret: "s", CallbackURL: "http://app.example/auth/callback"})})
	w := get(handler, "/auth/login?next=/service")
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "not reachable") || !strings.Contains(w.Body.String(), "next=%2Fservice") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}
