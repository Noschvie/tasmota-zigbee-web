// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package knx

import (
	"context"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/config"
	"github.com/noschvie/tasmota-zigbee-web/internal/simknx"
)

func TestSuits(t *testing.T) {
	for dpt, want := range map[string][3]bool{ // for switching, for the brightness, for dimming
		"1.001": {true, false}, "DPST-1-1": {true, false}, "DPT-1": {true, false}, "switch": {true, false}, "binaryValue": {true, false},
		"5.001": {false, true}, "DPST-5-1": {false, true}, "DPT-5": {false, true}, "Scaling": {false, true},
		"5.010": {false, false}, "angle": {false, false}, "valueTemp": {false, false}, "3.007": {false, false, true},
		"DPST-3-7": {false, false, true}, "DPT-3": {false, false, true}, "dimming": {false, false, true}, "3.008": {false, false},
		"": {true, true, true}, "something": {true, true, true},
	} {
		point := Datapoint{Type: dpt}
		if got := [3]bool{point.Suits(ForSwitch), point.Suits(ForBrightness), point.Suits(ForDimming)}; got != want {
			t.Errorf("%q: %v", dpt, got)
		}
	}
}

func TestDatapoints(t *testing.T) {
	points := []simknx.Point{
		{Address: "1/1/10", DPT: "switch", Title: "Küche Licht schalten"},
		{Address: "1/1/2", DPT: "DPST-5-1", Title: "Küche Licht Helligkeit"},
		{Address: "11/1/1", DPT: "9.001", Title: "Temperature"},
		{Address: "1/1/1", Title: "Untyped"},
	}
	for i := range 1200 { // several pages
		points = append(points, simknx.Point{Address: fmt.Sprintf("20/%d/%d", i/200, i%200+1), DPT: "1.001", Title: "Spare"})
	}
	server := httptest.NewServer(simknx.New(points...))
	defer server.Close()
	address, _ := url.Parse(server.URL)
	module := New(config.KNXConfig{URL: address, ClientID: simknx.ClientID, ClientSecret: simknx.ClientSecret}, Dependencies{Logger: slog.New(slog.DiscardHandler)})

	for search, want := range map[string]string{
		"":              "1/1/1 1/1/2 1/1/10 11/1/1", // sorted by number
		"KÜCHE":         "1/1/2 1/1/10",
		"licht 5.001":   "1/1/2",
		"dpt 9.001":     "11/1/1",
		"DPT5.001":      "1/1/2",
		"1/1/1":         "1/1/1 1/1/10",
		"küche 1.001":   "1/1/10",
		"küche unknown": "",
	} {
		found, err := module.Of("bridge").Datapoints(t.Context(), search)
		if err != nil {
			t.Fatal(err)
		}
		if search == "" && len(found) != len(points) {
			t.Errorf("%d datapoints, want %d", len(found), len(points))
		}
		var got []string
		for _, point := range found {
			if point.Title != "Spare" {
				got = append(got, point.Address)
			}
		}
		if text := strings.Join(got, " "); text != want {
			t.Errorf("%q: %s, want %s", search, text, want)
		}
	}

	server.Close()
	if _, err := module.Of("bridge").Datapoints(t.Context(), ""); err != nil {
		t.Errorf("the list was not kept: %v", err)
	}
	module.listedAt = time.Now().Add(-listLife)
	if _, err := module.Of("bridge").Datapoints(context.Background(), ""); err == nil {
		t.Error("no error without a gateway")
	}
}
