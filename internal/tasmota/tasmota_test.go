// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package tasmota

import (
	"fmt"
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
	c := SendPower("0xE1A7", PowerOn)
	if c.Name != "ZbSend" || c.Payload != `{"Device":"0xE1A7","Send":{"Power":"on"}}` {
		t.Errorf("command = %+v", c)
	}
	if _, ok := ParsePower("On; Restart 1"); ok {
		t.Error("invalid power accepted")
	}
}
