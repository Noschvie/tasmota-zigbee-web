// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package simkeycloak is a simulated Keycloak realm for tests and development.
// It signs in without a password and issues RS256-signed tokens with the claims
// of Keycloak (preferred_username, azp, resource_access).
//
// The tokens are taken from the Phylax Syslog Viewer (viewer/internal/auth/
// authtest, commit cf5f0f3).
package simkeycloak

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

const (
	ClientID     = "tasmota-zigbee-web"
	ClientSecret = "simulated-secret"
	// Role is the client role that grants access.
	Role = "zigbee-admin"

	realm = "/realms/sim"
	paths = realm + "/protocol/openid-connect"
)

// User is what the realm puts into the tokens.
type User struct {
	// Roles are client roles of ClientID.
	Roles []string
	// AuthorizedParty overrides azp, Nonce the nonce of the ID token.
	AuthorizedParty, Nonce string
}

type pendingCode struct {
	name, nonce, challenge, redirectURI string
}

// Realm is the handler of the simulated realm.
type Realm struct {
	http.Handler
	// Issuer is the address of the realm.
	Issuer string
	users  map[string]User
	key    *rsa.PrivateKey

	mu    sync.Mutex
	codes map[string]pendingCode
}

// New returns a realm that is served at origin, e.g. "http://127.0.0.1:8081".
func New(origin string, users map[string]User) *Realm {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	k := &Realm{Issuer: origin + realm, users: users, key: key, codes: map[string]pendingCode{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+realm+"/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, http.StatusOK, map[string]any{
			"issuer":                                k.Issuer,
			"authorization_endpoint":                origin + paths + "/auth",
			"token_endpoint":                        origin + paths + "/token",
			"jwks_uri":                              origin + paths + "/certs",
			"end_session_endpoint":                  origin + paths + "/logout",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("GET "+paths+"/certs", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "sim", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("GET "+paths+"/auth", k.authorize)
	mux.HandleFunc("POST "+paths+"/token", k.token)
	mux.HandleFunc("GET "+paths+"/logout", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, r.URL.Query().Get("post_logout_redirect_uri"), http.StatusFound)
	})
	k.Handler = mux
	return k
}

// authorize lists the users as links, and signs in the one in the parameter
// "user".
func (k *Realm) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	redirect, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || q.Get("client_id") != ClientID || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" ||
		q.Get("code_challenge") == "" || q.Get("nonce") == "" || q.Get("state") == "" {
		http.Error(w, "invalid authorization request", http.StatusBadRequest)
		return
	}
	name := q.Get("user")
	if _, known := k.users[name]; !known {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<!DOCTYPE html><title>Simulated Keycloak</title><h1>Simulated Keycloak</h1>")
		for _, name := range slices.Sorted(maps.Keys(k.users)) {
			q.Set("user", name)
			fmt.Fprintf(w, "<p><a href=\"?%s\">%s</a> %s</p>", html.EscapeString(q.Encode()), html.EscapeString(name), html.EscapeString(fmt.Sprint(k.users[name].Roles)))
		}
		return
	}
	code := rand.Text()
	k.mu.Lock()
	k.codes[code] = pendingCode{name: name, nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), redirectURI: q.Get("redirect_uri")}
	k.mu.Unlock()
	redirect.RawQuery = url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
	http.Redirect(w, r, redirect.String(), http.StatusFound)
}

func (k *Realm) token(w http.ResponseWriter, r *http.Request) {
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostFormValue("client_id"), r.PostFormValue("client_secret")
	}
	if id != ClientID || secret != ClientSecret {
		answer(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	}
	code := r.PostFormValue("code")
	k.mu.Lock()
	pending, ok := k.codes[code]
	delete(k.codes, code)
	k.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
	if !ok || r.PostFormValue("grant_type") != "authorization_code" || r.PostFormValue("redirect_uri") != pending.redirectURI ||
		base64.RawURLEncoding.EncodeToString(sum[:]) != pending.challenge {
		answer(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	user := k.users[pending.name]
	nonce, party := pending.nonce, ClientID
	if user.Nonce != "" {
		nonce = user.Nonce
	}
	if user.AuthorizedParty != "" {
		party = user.AuthorizedParty
	}
	now := time.Now()
	claims := func(more map[string]any) map[string]any {
		all := map[string]any{"iss": k.Issuer, "sub": pending.name + "-id", "preferred_username": pending.name,
			"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix()}
		maps.Copy(all, more)
		return all
	}
	answer(w, http.StatusOK, map[string]any{
		"access_token": k.sign(claims(map[string]any{"aud": "account", "azp": party, "typ": "Bearer",
			"resource_access": map[string]any{ClientID: map[string]any{"roles": user.Roles}, "account": map[string]any{"roles": []string{"view-profile"}}}})),
		"id_token":   k.sign(claims(map[string]any{"aud": ClientID, "azp": ClientID, "nonce": nonce})),
		"token_type": "Bearer",
		"expires_in": 300,
	})
}

func (k *Realm) sign(claims map[string]any) string {
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: k.key}, (&jose.SignerOptions{}).WithHeader("kid", "sim").WithType("JWT"))
	if err != nil {
		panic(err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		panic(err)
	}
	object, err := signer.Sign(payload)
	if err != nil {
		panic(err)
	}
	token, err := object.CompactSerialize()
	if err != nil {
		panic(err)
	}
	return token
}

func answer(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
