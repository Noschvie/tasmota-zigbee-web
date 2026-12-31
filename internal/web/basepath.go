// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"

	"github.com/a-h/templ"
)

// Taken from the Phylax Syslog Viewer (viewer/internal/web/basepath.go, commit cf5f0f3).
//
// The application can be published by a reverse proxy below a path prefix
// (BASE_PATH, e.g. "/zigbee"). Routes and the views work with paths relative
// to that prefix ("/devices/x"); appURL adds it wherever a URL leaves
// the server: in templates, redirects and HX-Redirect. The prefix comes from
// the configuration only, never from X-Forwarded-* headers.

type basePathKey struct{}

// withBasePath puts the base path into the request context for the templates.
func withBasePath(basePath string, next http.Handler) http.Handler {
	if basePath == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), basePathKey{}, basePath)))
	})
}

// basePathFrom returns the base path of the request, "" at the root.
func basePathFrom(ctx context.Context) string {
	basePath, _ := ctx.Value(basePathKey{}).(string)
	return basePath
}

// siteURL returns the URL of the path p (which starts with "/") below the base
// path: "/static/app.css" becomes "/zigbee/static/app.css". It is for what does
// not belong to a bridge: assets, the sign-in and links to other bridges.
func siteURL(ctx context.Context, p string) templ.SafeURL {
	return templ.SafeURL(basePathFrom(ctx) + p)
}

// appURL returns the URL of a path of the current bridge: with several bridges,
// "/pairing" becomes "/zigbee/bridges/tasmota_A1B2C3/pairing". Apart from
// siteURL it is the only way templates build links, form actions and stream URLs.
func appURL(ctx context.Context, p string) templ.SafeURL {
	return siteURL(ctx, bridgePathFrom(ctx)+p)
}

// mount serves handler below basePath. Requests outside the base path get
// 404, except /healthz, which the Docker health check calls at the root.
// The base path without trailing slash redirects to the start page.
func mount(basePath string, handler, healthz http.Handler) http.Handler {
	if basePath == "" {
		return handler
	}
	root := http.NewServeMux()
	root.Handle("GET /healthz", healthz)
	root.Handle(basePath+"/", http.StripPrefix(basePath, handler))
	root.Handle(basePath, http.RedirectHandler(basePath+"/", http.StatusMovedPermanently))
	return root
}
