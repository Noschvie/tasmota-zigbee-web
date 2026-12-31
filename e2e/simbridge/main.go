// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Command simbridge runs an MQTT broker with two simulated Zigbee bridges for
// development without hardware: simbridge [address] (default 127.0.0.1:1883).
package main

import (
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/simbridge"
)

func main() {
	address := "127.0.0.1:1883"
	if len(os.Args) > 1 {
		address = os.Args[1]
	}
	off, level, ct := 0, 120, 250
	on, bright := 1, 203
	five := 5.0
	lamp := []simbridge.Endpoint{
		{ID: 15, Input: []string{"0x0000", "0x0003", "0x0004", "0x0005", "0x0006", "0x0008", "0x0300"}, Output: []string{"0x0019"}},
		{ID: 242}}
	bridge, err := simbridge.Start(address, "tasmota_sim", "", "",
		simbridge.Device{Short: "0xE1A7", IEEE: "0x000D6F00AABBCCDD", Name: "Desk lamp", Model: "Zigbee 3.0 DALI CONV LI",
			Manufacturer: "Osram Sylvania", Power: &off, Dimmer: &level, CT: &ct, Endpoints: lamp, LinkQuality: 80,
			Attributes: map[string]simbridge.Attribute{
				"0000/4000": {Name: "SWBuildID", Value: "1.0.2", ReadOnly: true},
				"0006/4003": {Name: "StartUpOnOff", Value: 255.0},
				"0008/0011": {Name: "OnLevel", Value: 254.0}},
			Reporting: map[string]simbridge.Reporting{"0006/0000": {MinInterval: 1, MaxInterval: 3600}, "0008/0000": {MinInterval: 1, MaxInterval: 3600, ReportableChange: &five}},
			Bindings:  []simbridge.Binding{{Cluster: "0x0006", Endpoint: 15, ToDevice: simbridge.Coordinator, ToEndpoint: 1}}},
		simbridge.Device{Short: "0x5A10", IEEE: "0x000D6F00AABBCC07", Name: "Shelf lamp", Model: "Dimmable bulb", Manufacturer: "Example",
			Power: &on, Dimmer: &bright, LinkQuality: 97, Config: []string{"L01.1"}, Groups: map[int]map[int]simbridge.Scene{7: {}},
			Endpoints: []simbridge.Endpoint{{ID: 1, Input: []string{"0x0000", "0x0004", "0x0005", "0x0006", "0x0008"}, Output: []string{}}}},
		simbridge.Device{Short: "0x2916", IEEE: "0x000D6F00AABBCC05", Name: "Living room climate", Model: "TH01", Manufacturer: "Example",
			LinkQuality: 116, Values: map[string]any{"Temperature": 21.72, "Humidity": 47.73, "BatteryPercentage": 87},
			Endpoints: []simbridge.Endpoint{{ID: 1, Input: []string{"0x0000", "0x0001", "0x0402", "0x0405"}, Output: []string{}}}},
		simbridge.Device{Short: "0x3B07", IEEE: "0x000D6F00AABBCC06", Name: "Hallway motion", Model: "PIR", Manufacturer: "Example",
			LinkQuality: 64, Values: map[string]any{"Occupancy": 1, "Illuminance": 120, "BatteryPercentage": 55},
			Endpoints: []simbridge.Endpoint{{ID: 1, Input: []string{"0x0000", "0x0001", "0x0400", "0x0406"}, Output: []string{}}}},
		simbridge.Device{Short: "0x7C31", IEEE: "0x000D6F00AABBCC09", Name: "Front door", Model: "SNZB-04P", Manufacturer: "eWeLink",
			LinkQuality: 144, Values: map[string]any{"BatteryPercentage": 100},
			Endpoints: []simbridge.Endpoint{{ID: 1, Input: []string{"0x0000", "0x0001", "0x0500", "0xFC11"}, Output: []string{}}}},
		simbridge.Device{Short: "0x6E44", IEEE: "0x000D6F00AABBCC08", Name: "Wall remote", Model: "Remote", Manufacturer: "Example",
			LinkQuality: 73, Values: map[string]any{"BatteryPercentage": 91},
			Endpoints: []simbridge.Endpoint{{ID: 1, Input: []string{"0x0000", "0x0001"}, Output: []string{"0x0005", "0x0006", "0x0008"}}},
			Bindings: []simbridge.Binding{{Cluster: "0x0001", Endpoint: 1, ToDevice: simbridge.Coordinator, ToEndpoint: 1},
				{Cluster: "0x0006", Endpoint: 1, ToGroup: 7}, {Cluster: "0x0008", Endpoint: 1, ToDevice: "0x000D6F00AABBCC99", ToEndpoint: 1}}},
		simbridge.Device{Short: "0x4C21", IEEE: "0x000D6F00AABBCC02", Model: "Plug", Manufacturer: "Example", LinkQuality: 41},
		simbridge.Device{Short: "0x90B3", IEEE: "0x000D6F00AABBCC03", Name: "Unplugged lamp", Model: "Bulb", Power: &off,
			Manufacturer: "Example", LinkQuality: 12, Silent: true})
	if err != nil {
		log.Fatal(err)
	}
	bridge.SetOption("DeviceName", "Zigbee Bridge Hallway")
	bridge.Delay = 600 * time.Millisecond
	bridge.SetNeighbors("0x0000",
		simbridge.Neighbor{Short: "0xE1A7", Type: "Router", Relation: "Child", Quality: 142},
		simbridge.Neighbor{Short: "0x5A10", Type: "Router", Relation: "Sibling", Quality: 71},
		simbridge.Neighbor{Short: "0x2916", Type: "Device", Relation: "Child", Quality: 116})
	bridge.SetNeighbors("0xE1A7",
		simbridge.Neighbor{Short: "0x0000", Type: "Coordinator", Relation: "Parent", Quality: 128},
		simbridge.Neighbor{Short: "0x5A10", Type: "Router", Relation: "Sibling", Quality: 134},
		simbridge.Neighbor{Short: "0x4C21", Type: "Router", Relation: "Sibling", Quality: 38})
	bridge.SetNeighbors("0x5A10",
		simbridge.Neighbor{Short: "0x0000", Type: "Coordinator", Relation: "None", Quality: 66},
		simbridge.Neighbor{Short: "0xE1A7", Type: "Router", Relation: "Sibling", Quality: 121},
		simbridge.Neighbor{Short: "0x3B07", Type: "Device", Relation: "Child", Quality: 64},
		simbridge.Neighbor{Short: "0x4C21", Type: "Router", Relation: "Child", Quality: 88},
		simbridge.Neighbor{Short: "0x77F2", Type: "Device", Relation: "Child", Quality: 31}) // forgotten by the bridge
	bridge.OnOpen = func() { // someone resets a new lamp
		time.Sleep(3 * time.Second)
		dark, dim := 0, 254
		bridge.Join(simbridge.Device{Short: "0x7D10", IEEE: "0x000D6F00AABBCC04", Model: "New bulb", Manufacturer: "Example",
			LinkQuality: 120, Power: &dark, Dimmer: &dim,
			Endpoints: []simbridge.Endpoint{{ID: 1, Input: []string{"0x0000", "0x0006", "0x0008"}, Output: []string{}}}})
	}
	dark := 0
	second, err := bridge.Another("tasmota_sim2",
		simbridge.Device{Short: "0xE1A7", IEEE: "0x000D6F00AABBDD01", Name: "Garage light", Model: "Dimmable bulb", Manufacturer: "Example",
			Power: &dark, Dimmer: &level, LinkQuality: 105, Config: []string{"L01.1"},
			Endpoints: []simbridge.Endpoint{{ID: 1, Input: []string{"0x0000", "0x0004", "0x0005", "0x0006", "0x0008"}, Output: []string{}}}})
	if err != nil {
		log.Fatal(err)
	}
	second.SetOption("DeviceName", "Zigbee Bridge Garage")
	second.Delay = bridge.Delay
	fmt.Printf("simulated bridges tasmota_sim and tasmota_sim2 on mqtt://%s\n", bridge.Address())

	go func() { // someone goes through the front door
		for open := 1; ; open = 1 - open {
			time.Sleep(20 * time.Second)
			for _, value := range []string{fmt.Sprintf(`"ZoneStatus":%d,"Contact":%d`, open, open), `"FC11/2000":0`} {
				bridge.Publish("tele", "SENSOR", `{"ZbReceived":{"0x7C31":{"Device":"0x7C31",`+value+`,"Endpoint":1,"LinkQuality":144}}}`, false)
			}
		}
	}()

	// SIGUSR1 and SIGUSR2 take the first bridge offline and online again.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGUSR1, syscall.SIGUSR2)
	for s := range signals {
		switch s {
		case syscall.SIGUSR1:
			bridge.SetOnline(false)
		case syscall.SIGUSR2:
			bridge.SetOnline(true)
		default:
			return
		}
	}
}
