// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Command simknx runs a simulated Semantic KNX Gateway for development without
// a KNX bus: simknx [address] (default 127.0.0.1:3000). A line like
// "1/1/1 true" or "1/1/3 40" on the standard input is a telegram on the bus;
// "1/1/7 9" starts to dim up, "1/1/7 1" down, and "1/1/7 0" stops.
package main

import (
	"bufio"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/simknx"
)

func main() {
	address := "127.0.0.1:3000"
	if len(os.Args) > 1 {
		address = os.Args[1]
	}
	points := []simknx.Point{
		simknx.Point{Address: "1/1/1", DPT: "1.001", Title: "Desk lamp switch", Seen: true},
		simknx.Point{Address: "1/1/2", DPT: "1.001", Title: "Desk lamp switch status"},
		simknx.Point{Address: "1/1/3", DPT: "5.001", Title: "Desk lamp brightness", Seen: true},
		simknx.Point{Address: "1/1/4", DPT: "5.001", Title: "Desk lamp brightness status"},
		simknx.Point{Address: "1/1/5", DPT: "1.001", Title: "New push button"},
		simknx.Point{Address: "1/1/6", DPT: "9.001", Title: "Room temperature", Seen: true},
		simknx.Point{Address: "1/1/7", DPT: "3.007", Title: "Desk lamp dimming", Seen: true},
		simknx.Point{Address: "1/2/1", DPT: "1.019", Title: "Front door contact"},
		simknx.Point{Address: "1/2/2", DPT: "1.005", Title: "Front door sensor housing"}}
	for i, room := range []string{"Kitchen", "Living room", "Bedroom", "Office", "Bathroom", "Hall", "Garage", "Garden"} {
		for j, kind := range []struct{ title, dpt string }{{"ceiling lamp switch", "switch"}, {"ceiling lamp switch status", "switch"},
			{"ceiling lamp dimming", "dimming"}, {"ceiling lamp brightness", "scaling"}, {"ceiling lamp brightness status", "scaling"},
			{"blinds up/down", "upDown"}, {"temperature", "valueTemp"}, {"spare", ""}} {
			points = append(points, simknx.Point{Address: fmt.Sprintf("2/%d/%d", i, j+1), DPT: kind.dpt, Title: room + " " + kind.title})
		}
	}
	gateway := simknx.New(points...)
	server := &http.Server{Addr: address, Handler: gateway, ReadHeaderTimeout: 5 * time.Second}
	go func() { log.Fatal(server.ListenAndServe()) }()
	fmt.Printf("simulated KNX gateway on http://%s, client %s, secret %s\n", address, simknx.ClientID, simknx.ClientSecret)

	go func() {
		for known := 0; ; time.Sleep(100 * time.Millisecond) {
			for _, write := range gateway.Writes()[known:] {
				fmt.Printf("written: %s = %s\n", write.Address, write.Value)
				known++
			}
		}
	}()
	lines := bufio.NewScanner(os.Stdin)
	for lines.Scan() {
		if target, value, ok := strings.Cut(strings.TrimSpace(lines.Text()), " "); ok {
			gateway.Telegram(target, strings.TrimSpace(value))
		}
	}
	select {}
}
