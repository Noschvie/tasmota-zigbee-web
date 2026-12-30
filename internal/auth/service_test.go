// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/config"
)

// The sign-in itself is tested with the pages, in internal/web.

func TestSessionExpires(t *testing.T) {
	now := time.Now()
	s := New(config.OIDCConfig{})
	s.now = func() time.Time { return now }
	s.sessions["x"] = &Session{Username: "alice", ExpiresAt: now.Add(SessionDuration)}
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(s.Cookie("x", now.Add(SessionDuration)))
	now = now.Add(SessionDuration - time.Second)
	if s.Session(r) == nil {
		t.Error("expired too early")
	}
	now = now.Add(time.Second)
	if s.Session(r) != nil || len(s.sessions) != 0 {
		t.Error("still active")
	}
}

func TestSafeNext(t *testing.T) {
	for next, want := range map[string]string{
		"": "/", "/groups": "/groups", "/map?x=y": "/map?x=y",
		"//evil.example": "/", "/\\evil.example": "/", "https://evil.example": "/", "groups": "/", "/auth/login": "/", "/x\r\ny": "/",
	} {
		if got := SafeNext(next); got != want {
			t.Errorf("SafeNext(%q) = %q, want %q", next, got, want)
		}
	}
}

func TestCookiesAndLogoutURL(t *testing.T) {
	for _, test := range []struct{ base, callback, session, state, logout string }{
		{"", "https://home.example/auth/callback", "/", "/auth", "https://home.example/"},
		{"/zigbee", "https://home.example/zigbee/auth/callback", "/zigbee", "/zigbee/auth", "https://home.example/zigbee/"},
	} {
		s := New(config.OIDCConfig{BasePath: test.base, CallbackURL: test.callback, CookieSecure: true})
		session, state := s.Cookie("x", time.Now().Add(time.Hour)), s.StateCookie("y")
		if session.Path != test.session || state.Path != test.state || !session.Secure || !state.Secure || s.PostLogoutURL() != test.logout {
			t.Errorf("%q: %v, %v, %s", test.base, session, state, s.PostLogoutURL())
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestInternalURL(t *testing.T) {
	var seen string
	transport := issuerTransport{
		base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seen = r.URL.String()
			return &http.Response{Body: http.NoBody}, nil
		}),
		issuerURL: "https://id.example/realms/home", internalURL: "http://keycloak:8080/realms/home",
	}
	for address, want := range map[string]string{
		"https://id.example/realms/home/protocol/openid-connect/certs": "http://keycloak:8080/realms/home/protocol/openid-connect/certs",
		"https://id.example/realms/homes/x":                            "https://id.example/realms/homes/x",
	} {
		if _, err := transport.RoundTrip(httptest.NewRequest("GET", address, nil)); err != nil || seen != want {
			t.Errorf("%s went to %s, %v", address, seen, err)
		}
	}
}
