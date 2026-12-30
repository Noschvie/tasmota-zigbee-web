// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Command simkeycloak runs a simulated Keycloak realm for development:
// simkeycloak [address] (default 127.0.0.1:8081). It signs in without a
// password, so never use it for anything else.
package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/simkeycloak"
)

func main() {
	address := "127.0.0.1:8081"
	if len(os.Args) > 1 {
		address = os.Args[1]
	}
	realm := simkeycloak.New("http://"+address, map[string]simkeycloak.User{"alice": {Roles: []string{simkeycloak.Role}}, "bob": {}})
	fmt.Printf("simulated Keycloak: alice has the role %s, bob does not\n\n", simkeycloak.Role)
	fmt.Printf("OIDC_ISSUER_URL=%s\nOIDC_CLIENT_SECRET=%s\nOIDC_CALLBACK_URL=http://127.0.0.1:8090/auth/callback\nOIDC_COOKIE_SECURE=false\n",
		realm.Issuer, simkeycloak.ClientSecret)
	server := &http.Server{Addr: address, Handler: realm, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.ListenAndServe())
}
