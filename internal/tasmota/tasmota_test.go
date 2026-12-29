// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package tasmota

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func topics(t *testing.T) Topics {
	t.Helper()
	topics, err := NewTopics("bridge", DefaultFullTopic, DefaultPrefixes)
	if err != nil {
		t.Fatal(err)
	}
	return topics
}

func parse(t *testing.T, topic, payload string) Message {
	t.Helper()
	message, err := topics(t).Parse(topic, []byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	return message
}

func TestTopics(t *testing.T) {
	custom, err := NewTopics("bridge", "home/%topic%/%prefix%", "c,s,t")
	if err != nil {
		t.Fatal(err)
	}
	if got := custom.Command("ZbSend"); got != "home/bridge/c/ZbSend" {
		t.Errorf("command = %s", got)
	}
	if got := strings.Join(custom.Subscriptions(), " "); got != "home/bridge/s/# home/bridge/t/#" {
		t.Errorf("subscriptions = %s", got)
	}
	if kind, rest := custom.Split("home/bridge/t/LWT"); kind != Tele || rest != "LWT" {
		t.Errorf("split = %v %q", kind, rest)
	}
	if kind, _ := topics(t).Split("tele/bridge2/LWT"); kind != Unknown {
		t.Error("topic of another device accepted")
	}
}

func TestParseInfo(t *testing.T) {
	m := parse(t, "tele/bridge/SENSOR", `{"ZbInfo":{"0xE1A7":{"Device":"0xE1A7","Name":"Desk","IEEEAddr":"0x000d6f00aabbccdd",`+
		`"ModelId":"DALI","Manufacturer":"Osram","Endpoints":[15,242],"Config":["O01"],"Power":1,"Reachable":true,"LastSeen":3,"LinkQuality":80}}}`)
	if len(m.Info) != 1 {
		t.Fatalf("info = %+v", m.Info)
	}
	d := m.Info[0]
	if d.ShortAddress != "0xE1A7" || d.IEEEAddress != "0x000D6F00AABBCCDD" || d.Name != "Desk" || d.Model != "DALI" ||
		d.Manufacturer != "Osram" || d.Power == nil || !*d.Power || *d.LinkQuality != 80 || !*d.Reachable {
		t.Errorf("device = %+v", d)
	}
}

func TestParseLight(t *testing.T) {
	for config, want := range map[string]int{
		`["O01","L01.2"]`:    2,
		`["L0F.1"]`:          1,
		`["L.1"]`:            1,
		`["L01.0"]`:          0,
		`["L01.1","L02.5"]`:  5,
		`["O01"]`:            -1,
		`["L01","L01.9",""]`: -1,
		`"L01.1"`:            -1,
	} {
		d := parse(t, "tele/bridge/SENSOR", `{"ZbInfo":{"0xE1A7":{"Device":"0xE1A7","Config":`+config+`}}}`).Info[0]
		got := -1
		if d.Light != nil {
			got = *d.Light
		}
		if got != want {
			t.Errorf("%s: light = %d, want %d", config, got, want)
		}
	}
}

func TestParseLights(t *testing.T) {
	m := parse(t, "stat/bridge/RESULT", `{"ZbLight":{"Desk":{"Device":"0xE1A7","Light":2,"Power":0,"Dimmer":130}}}`)
	if len(m.Lights) != 1 || m.Lights[0].ShortAddress != "0xE1A7" || m.Lights[0].Light == nil || *m.Lights[0].Light != 2 || m.Lights[0].Power != nil {
		t.Errorf("lights = %+v", m.Lights)
	}
	for _, payload := range []string{`{"ZbLight":{"0xE1A7":{"Device":"0xE1A7"}}}`, `{"ZbLight":{"0xE1A7":{"Light":-1}}}`} {
		if m := parse(t, "stat/bridge/RESULT", payload); len(m.Lights) != 1 || m.Lights[0].Light != nil {
			t.Errorf("%s: %+v", payload, m.Lights)
		}
	}
}

func TestParseReceived(t *testing.T) {
	for payload, want := range map[string]string{
		`{"ZbReceived":{"0xE1A7":{"Device":"0xE1A7","Power":0,"Endpoint":15,"LinkQuality":78}}}`: "off",
		`{"ZbReceived":{"0xE1A7":{"Device":"0xE1A7","Power":true,"Endpoint":15}}}`:               "on",
		`{"ZbReceived":{"Desk":{"Device":"0xE1A7","Name":"Desk","Power":1}}}`:                    "on",
		`{"ZbReceived":{"0xE1A7":{"Device":"0xE1A7","Dimmer":12}}}`:                              "unknown",
	} {
		m := parse(t, "tele/bridge/SENSOR", payload)
		if len(m.Received) != 1 || m.Received[0].ShortAddress != "0xE1A7" {
			t.Fatalf("%s: %+v", payload, m)
		}
		got := "unknown"
		if p := m.Received[0].Power; p != nil {
			got = map[bool]string{true: "on", false: "off"}[*p]
		}
		if got != want {
			t.Errorf("%s: power %s, want %s", payload, got, want)
		}
	}
}

func TestParseOther(t *testing.T) {
	if m := parse(t, "tele/bridge/LWT", "Online"); m.LWT != "Online" {
		t.Errorf("LWT = %+v", m)
	}
	if m := parse(t, "stat/bridge/RESULT", `{"ZbStatus1":[{"Device":"0xE1A7","Name":"Desk"},{"Device":"0x0002"}]}`); len(m.DeviceList) != 2 || m.DeviceList[0].Name != "Desk" {
		t.Errorf("list = %+v", m.DeviceList)
	}
	if m := parse(t, "stat/bridge/RESULT", `{"ZbStatus1":[]}`); m.DeviceList == nil {
		t.Error("empty list is not a list")
	}
	if m := parse(t, "stat/bridge/RESULT", `{"ZbSend":"Done"}`); m.Results["ZbSend"] != "Done" {
		t.Errorf("results = %+v", m.Results)
	}
	if m := parse(t, "tele/bridge/RESULT", `{"ZbState":{"Status":30,"IEEEAddr":"0x000D6F00AABBCCDD","ShortAddr":"0xE1A7"}}`); m.Announced == nil {
		t.Error("announcement not read")
	}
	if m := parse(t, "stat/bridge/POWER", "ON"); m.Results != nil {
		t.Errorf("plain text = %+v", m)
	}
}

// The answer to ZbConfig holds the network key; nothing of it may survive.
func TestNetworkKeyIsDropped(t *testing.T) {
	const payload = `{"ZbConfig":{"Channel":11,"KeyL":"0x1122334455667788","KeyH":"0x99AABBCCDDEEFF00"}}`
	m := parse(t, "stat/bridge/RESULT", payload)
	if got := fmt.Sprintf("%+v", m); strings.Contains(got, "1122") || strings.Contains(got, "99AA") {
		t.Errorf("message keeps the key: %s", got)
	}
	_, err := topics(t).Parse("stat/bridge/RESULT", []byte(payload[:len(payload)-2]))
	if err == nil || strings.Contains(err.Error(), "1122") {
		t.Errorf("error = %v", err)
	}
}

func TestSendPower(t *testing.T) {
	c := ToDevice("0xE1A7", 0).Power(PowerOn)
	if c.Name != "ZbSend" || c.Payload != `{"Device":"0xE1A7","Send":{"Power":"on"}}` {
		t.Errorf("command = %+v", c)
	}
	if _, ok := ParsePower("On; Restart 1"); ok {
		t.Error("invalid power accepted")
	}
}

// The messages of ZbProbe and pairing, as in the Tasmota documentation.
func TestParseZbState(t *testing.T) {
	state := func(fields string) Message { return parse(t, "tele/bridge/RESULT", `{"ZbState":{`+fields+`}}`) }
	if m := state(`"Status":32,"ActiveEndpoints":["0x0F","0xF2"]`); !slices.Equal(m.ActiveEndpoints, []int{15, 242}) {
		t.Errorf("endpoints = %v", m.ActiveEndpoints)
	}
	if m := state(`"Status":32,"ActiveEndpoints":[]`); m.ActiveEndpoints == nil {
		t.Error("empty endpoint list is not a list")
	}
	m := state(`"Status":33,"Device":"0xe1a7","Endpoint":"0x0F","ProfileId":"0x0104","DeviceId":"0x0102","InClusters":["0x0000","0x0b04","x"],"OutClusters":["0x0019"]`)
	if c := m.Clusters; c == nil || c.ShortAddress != "0xE1A7" || c.Endpoint != 15 ||
		!slices.Equal(c.Input, []string{"0x0000", "0x0B04"}) || !slices.Equal(c.Output, []string{"0x0019"}) {
		t.Errorf("clusters = %+v", c)
	}
	if m := state(`"Status":21,"Message":"Enable Pairing mode for 60 seconds"`); m.PermitJoin == nil || !*m.PermitJoin {
		t.Error("open network not read")
	}
	if m := state(`"Status":20,"Message":"Disable Pairing mode"`); m.PermitJoin == nil || *m.PermitJoin {
		t.Error("closed network not read")
	}
	if m := state(`"Status":34,"IEEEAddr":"0x000D6F00AABBCCDD","ShortAddr":"0xE1A7","ParentNetwork":"0x0000"`); m.Announced == nil || m.PermitJoin != nil {
		t.Errorf("join = %+v", m)
	}
}

func TestParseValues(t *testing.T) {
	m := parse(t, "tele/bridge/SENSOR", `{"ZbInfo":{"0xE1A7":{"Device":"0xE1A7","Endpoints":[15,"0xF2"],"Dimmer":0,"CT":350,"LinkQuality":255}}}`)
	d := m.Info[0]
	if !slices.Equal(d.Endpoints, []int{15, 242}) || d.Dimmer == nil || *d.Dimmer != 0 || *d.CT != 350 || d.LinkQuality != nil {
		t.Errorf("device = %+v", d)
	}
	if d := parse(t, "tele/bridge/SENSOR", `{"ZbReceived":{"0xE1A7":{"Dimmer":255,"CT":65535}}}`).Received[0]; d.Dimmer != nil || d.CT != nil || d.Endpoints != nil {
		t.Errorf("unknown values = %+v", d)
	}
	if m := parse(t, "stat/bridge/RESULT", `{"0xE1A7":{"Name":"Desk"}}`); m.Renamed == nil || *m.Renamed != (DeviceRef{"0xE1A7", "Desk"}) {
		t.Errorf("renamed = %+v", m.Renamed)
	}
}

func TestDimmerConversion(t *testing.T) {
	for percent := 0; percent <= 100; percent++ {
		if got := DimmerPercent(DimmerRaw(percent)); got != percent {
			t.Errorf("%d %% becomes %d %%", percent, got)
		}
	}
	if DimmerRaw(100) != 254 || DimmerPercent(1) != 1 || DimmerPercent(254) != 100 {
		t.Error("limits are wrong")
	}
}

func TestCheckName(t *testing.T) {
	for name, valid := range map[string]bool{
		"Desk": true, "Küche 1": true, strings.Repeat("x", 32): true,
		"": false, " Desk": false, "a,b": false, strings.Repeat("x", 33): false, strings.Repeat("ü", 17): false, "a\nb": false, "a\xff": false,
	} {
		if err := CheckName(name); (err == nil) != valid {
			t.Errorf("%q: %v", name, err)
		}
	}
}

func TestCommands(t *testing.T) {
	for want, c := range map[string]Command{
		`ZbSend {"Device":"0xE1A7","Send":{"Dimmer":254}}`: ToDevice("0xE1A7", 0).Dimmer(100),
		`ZbSend {"Device":"0xE1A7","Send":{"CT":300}}`:     ToDevice("0xE1A7", 0).CT(300),
		`ZbSend {"Device":"0xE1A7","Read":{"CT":true}}`:    ToDevice("0xE1A7", 0).Read("CT"),
		`ZbName 0xE1A7,Desk`:                               SetName("0xE1A7", "Desk"),
		`ZbProbe 0xE1A7`:                                   Probe("0xE1A7"),
		`ZbPermitJoin 1`:                                   PermitJoin(true),
		`ZbPermitJoin 0`:                                   PermitJoin(false),
	} {
		if got := c.Name + " " + c.Payload; got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestNetwork(t *testing.T) {
	topics, err := NewTopics("bridge", DefaultFullTopic, DefaultPrefixes)
	if err != nil {
		t.Fatal(err)
	}
	for payload, want := range map[string]Network{
		`{"Hostname":"zb-1","IPAddress":"192.0.2.10","Webserver":2}`:                                                        {"zb-1", "192.0.2.10", true},
		`{"Hostname":"zb-1","IPAddress":"192.0.2.10","Webserver":0}`:                                                        {"zb-1", "192.0.2.10", false},
		`{"Hostname":"zb-1","IPAddress":"0.0.0.0","Webserver":2,"Ethernet":{"Hostname":"zb-eth","IPAddress":"192.0.2.11"}}`: {"zb-eth", "192.0.2.11", true},
		`{"Hostname":"zb-1","IPAddress":"evil.example/x"}`:                                                                  {"zb-1", "", true},
	} {
		message, err := topics.Parse("stat/bridge/STATUS5", []byte(`{"StatusNET":`+payload+`}`))
		if err != nil || message.Network == nil || *message.Network != want {
			t.Errorf("%s = %+v, %v", payload, message.Network, err)
		}
	}
}
