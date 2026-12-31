// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/noschvie/tasmota-zigbee-web/internal/auth"
)

// Taken from the Phylax Syslog Viewer (viewer/internal/web/signin.go, commit
// cf5f0f3); the event stream and the answers to htmx differ.

// Account is who uses the page. The templates read it from the context.
type Account struct {
	// SignIn is false if the sign-in is switched off (AUTH_DISABLED).
	SignIn bool
	// Username is empty while nobody is signed in.
	Username string
	// Role is the client role that grants access.
	Role string
	// CSRFToken is sent with every action.
	CSRFToken string
}

// Label names the account button of the phone header.
func (a Account) Label() string {
	if !a.SignIn {
		return "Account: no sign-in"
	}
	return "Account: " + a.Username
}

// Initial is the letter of the avatar.
func (a Account) Initial() string {
	for _, r := range a.Username {
		return strings.ToUpper(string(r))
	}
	return "?"
}

type accountKey struct{}

func accountFrom(ctx context.Context) Account {
	account, _ := ctx.Value(accountKey{}).(Account)
	return account
}

func withAccount(r *http.Request, account Account) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), accountKey{}, account))
}

// SignInView is the sign-in page.
type SignInView struct {
	// Next is the local path to return to.
	Next  string
	Error string
}

// LoginURL starts the sign-in.
func (v SignInView) LoginURL() string {
	return "/auth/login?" + url.Values{"next": {v.Next}}.Encode()
}

// ForbiddenView is the page for users without the role.
type ForbiddenView struct {
	Username, Role, ClientID string
}

// requireSession lets requests with a session that carries the client role
// through. Others get the sign-in page (401) or, signed in without the role,
// the page "Access denied" (403). htmx reloads its page, which then shows one
// of them; the event stream and the session check only get the status.
func (h *handler) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.Auth == nil {
			next.ServeHTTP(w, withAccount(r, Account{CSRFToken: h.csrfToken}))
			return
		}
		session := h.Auth.Session(r)
		account := Account{SignIn: true, Role: h.Auth.RequiredRole()}
		status := http.StatusUnauthorized
		if session != nil {
			account.Username, account.CSRFToken = session.Username, session.CSRFToken
			status = http.StatusForbidden
		}
		r = withAccount(r, account)
		switch {
		case session != nil && session.Authorized:
			next.ServeHTTP(w, r)
		case r.Header.Get("HX-Request") == "true":
			w.Header().Set("HX-Refresh", "true")
			w.WriteHeader(status)
		case strings.HasSuffix(r.URL.Path, "/events") || r.URL.Path == sessionPath:
			w.WriteHeader(status)
		case session != nil:
			h.render(w, r, status, ForbiddenPage(h.signInMeta("Access denied"), ForbiddenView{
				Username: session.Username, Role: account.Role, ClientID: h.Auth.ClientID(),
			}))
		default:
			view := SignInView{Next: "/"}
			if r.Method == http.MethodGet {
				view.Next = r.URL.RequestURI()
			}
			h.render(w, r, status, SignInPage(h.signInMeta("Sign in"), view))
		}
	})
}

// sessionPath tells a page that has lost its event stream whether it has to be
// loaded again to sign in.
const sessionPath = "/auth/session"

// signedIn says whether the session of a running request is still valid. An
// event stream outlives it otherwise.
func (h *handler) signedIn(r *http.Request) bool {
	return h.Auth == nil || h.Auth.Session(r) != nil
}

func (h *handler) signInMeta(title string) PageMeta {
	return PageMeta{Title: title, Version: h.Version, AssetVersion: h.assetVersion}
}

// authRoutes adds the routes of the sign-in; without sign-in there are none.
func (h *handler) authRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/login", h.login)
	mux.HandleFunc("GET /auth/callback", h.callback)
	mux.HandleFunc("POST /auth/logout", h.logout)
}

func (h *handler) signInPage(w http.ResponseWriter, r *http.Request, status int, view SignInView) {
	h.render(w, withAccount(r, Account{SignIn: true}), status, SignInPage(h.signInMeta("Sign in"), view))
}

func (h *handler) login(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	next := auth.SafeNext(r.URL.Query().Get("next"))
	location, state, err := h.Auth.BeginLogin(r.Context(), next)
	if err != nil {
		h.Logger.Error("sign-in could not start", "error", err.Error())
		h.signInPage(w, r, http.StatusBadGateway, SignInView{Next: next, Error: "Keycloak is not reachable or not configured correctly. The log has the reason."})
		return
	}
	http.SetCookie(w, h.Auth.StateCookie(state))
	http.Redirect(w, r, location, http.StatusFound)
}

func (h *handler) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// The URL carries the authorization code: do not pass it on as referrer.
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.SetCookie(w, h.Auth.ClearStateCookie())
	query := r.URL.Query()
	if reason := query.Get("error"); reason != "" {
		h.signInPage(w, r, http.StatusUnauthorized, SignInView{Next: "/", Error: "Keycloak did not sign you in (" + reason + ")."})
		return
	}
	state := query.Get("state")
	if !h.Auth.StateCookieMatches(r, state) {
		h.signInPage(w, r, http.StatusBadRequest, SignInView{Next: "/", Error: "The sign-in has expired or was started in another browser. Please sign in again."})
		return
	}
	sessionID, session, next, err := h.Auth.CompleteLogin(r.Context(), state, query.Get("code"))
	if err != nil {
		h.Logger.Warn("sign-in failed", "error", err.Error())
		h.signInPage(w, r, http.StatusUnauthorized, SignInView{Next: "/", Error: "Please try again. If it keeps failing, the log has the reason."})
		return
	}
	h.Auth.Drop(r)
	h.Logger.Info("signed in", "user", session.Username, "authorized", session.Authorized)
	http.SetCookie(w, h.Auth.Cookie(sessionID, session.ExpiresAt))
	http.Redirect(w, r, string(siteURL(r.Context(), next)), http.StatusSeeOther)
}

func (h *handler) logout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	idToken, result := h.Auth.Logout(h.Auth.SessionID(r), r.PostForm.Get("csrf_token"))
	if result == auth.LogoutInvalidCSRF {
		http.Error(w, "The page was out of date. Load it again and sign out.", http.StatusForbidden)
		return
	}
	// Without an ID token Keycloak asks the user to confirm, so a forged
	// request cannot end the Keycloak session.
	http.SetCookie(w, h.Auth.ClearCookie())
	http.Redirect(w, r, h.Auth.EndSessionURL(r.Context(), idToken, h.Auth.PostLogoutURL()), http.StatusSeeOther)
}
