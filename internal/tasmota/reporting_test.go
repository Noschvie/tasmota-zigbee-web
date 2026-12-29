// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package tasmota

import (
	"reflect"
	"strings"
	"testing"
)

func parsed(t *testing.T, payload string) Message {
	t.Helper()
	topics, err := NewTopics("bridge", DefaultFullTopic, DefaultPrefixes)
	if err != nil {
		t.Fatal(err)
	}
	m, err := topics.Parse("tele/bridge/RESULT", []byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestParseReporting(t *testing.T) {
	m := parsed(t, `{"ZbReceived":{"0xE1A7":{"Device":"0xE1A7","Name":"Lamp","ReadConfig":{
		"0008/0000":{"Dimmer":true,"MinInterval":1,"MaxInterval":3600,"ReportableChange":5},
		"0008/0001":{"DirectionReceived":true,"TimeoutPeriod":0},
		"0008/0002":{"Status":139,"StatusMsg":"NOT_FOUND"},
		"0008/0003":{"MinInterval":4294967295,"MaxInterval":4294967295}},"Endpoint":15,"LinkQuality":80}}}`)
	want := []ReportingAnswer{{ShortAddress: "0xE1A7", Known: []Reporting{
		{Target: Target{15, 8, 0}, Min: 1, Max: 3600, Change: 5},
		{Target: Target{15, 8, 2}, Status: 139},
		{Target: Target{15, 8, 3}, Min: ReportingOff, Max: ReportingOff}}}}
	if !reflect.DeepEqual(m.Reporting, want) {
		t.Errorf("got %+v", m.Reporting)
	}
	if !m.Reporting[0].Known[1].Off() || !m.Reporting[0].Known[2].Off() || m.Reporting[0].Known[0].Off() {
		t.Error("wrong Off")
	}
	if len(m.Received) != 1 || len(m.Received[0].Values) != 0 {
		t.Errorf("a configuration is no value: %+v", m.Received)
	}

	// Devices only name what they have refused.
	if m := parsed(t, `{"ZbReceived":{"0xE1A7":{"Device":"0xE1A7","ConfigResponse":{},"Endpoint":15}}}`); len(m.Reporting) != 1 || !m.Reporting[0].Changed || m.Reporting[0].Status != 0 {
		t.Errorf("accepted: %+v", m.Reporting)
	}
	if m := parsed(t, `{"ZbReceived":{"0xE1A7":{"Device":"0xE1A7","ConfigResponse":{"Power":{"Status":140,"StatusMsg":"UNREPORTABLE_ATTRIBUTE"}}}}}`); len(m.Reporting) != 1 || m.Reporting[0].Status != 140 || m.Reporting[0].Text != "UNREPORTABLE_ATTRIBUTE" {
		t.Errorf("refused: %+v", m.Reporting)
	}
	if m := parsed(t, `{"ZbReceived":{"0xE1A7":{"Device":"0xE1A7","Power":1}}}`); m.Reporting != nil {
		t.Errorf("a value is no configuration: %+v", m.Reporting)
	}
}

func TestNewReporting(t *testing.T) {
	temperature, power := Target{1, 0x0402, 0}, Target{15, 6, 0}
	for name, test := range map[string]struct {
		target                 Target
		min, max, change, want string // payload or problem
	}{
		"number":         {temperature, "30", " 600 ", "0.5", `{"Config":{"0402/0000":{"MaxInterval":600,"MinInterval":30,"ReportableChange":0.5}},"Device":"0x0001","Endpoint":1}`},
		"switch":         {power, "0", "0", "ignored", `{"Config":{"0006/0000":{"MaxInterval":0,"MinInterval":0}},"Device":"0x0001","Endpoint":15}`},
		"too fine":       {temperature, "30", "600", "0.001", "multiple of 0.01"},
		"too large":      {temperature, "30", "600", "400", "between 0 and 327.67"},
		"negative":       {temperature, "30", "600", "-1", "between 0 and"},
		"no change":      {temperature, "30", "600", "", "must be a number"},
		"order":          {power, "60", "30", "", "must not be greater"},
		"off by number":  {power, "1", "65535", "", "between 0 and 65534"},
		"no time":        {power, "", "30", "", "shortest time"},
		"not reportable": {Target{1, 0, 5}, "1", "30", "", "cannot be set up"},
		"keys":           {Target{1, 0x21, 5}, "1", "30", "", "security keys"},
	} {
		r, err := NewReporting(test.target, test.min, test.max, test.change)
		got := ""
		if err != nil {
			got = err.Error()
		} else {
			got = r.Command("0x0001").Payload
		}
		if !strings.Contains(got, test.want) {
			t.Errorf("%s: %s", name, got)
		}
	}
	off, err := NoReporting(temperature)
	if err != nil || !strings.Contains(off.Command("0x0001").Payload, `"MaxInterval":65535`) {
		t.Errorf("off: %v, %+v", err, off)
	}
	if !(Reporting{Status: 139}).Same(off) || (Reporting{Max: 60}).Same(off) {
		t.Error("wrong comparison with off")
	}
	if a, b := (Reporting{Max: 60, Change: 0.49999998}), (Reporting{Max: 60, Change: 0.5}); !a.Same(b) || (Reporting{Max: 60, Change: 0.51}).Same(b) {
		t.Error("wrong comparison of the change")
	}
}

// Every suggestion must be accepted as it is offered.
func TestSuggestedReporting(t *testing.T) {
	for _, r := range SuggestedReporting() {
		r.Endpoint = 1
		if _, ok := r.Attribute(); !ok {
			t.Errorf("%+v is not a known attribute", r)
		}
		text := func(v int) string { return formatNumber(float64(v)) }
		if got, err := NewReporting(r.Target, text(r.Min), text(r.Max), formatNumber(r.Change)); err != nil || got != r {
			t.Errorf("%s: %+v, %v", r.Label(), got, err)
		}
	}
}

func TestBindings(t *testing.T) {
	m := parsed(t, `{"ZbBindState":{"Device":"0xE1A7","Name":"Lamp","Status":0,"StatusMsg":"SUCCESS","Total":4,"Start":2,"Bindings":[
		{"Cluster":"0x0006","Endpoint":15,"ToDevice":"0x00124B00AABBCC00","ToEndpoint":1},{"Cluster":"0x0008","Endpoint":15,"ToGroup":100}]}}`)
	want := &BindingReport{ShortAddress: "0xE1A7", Total: 4, Start: 2, Bindings: []Binding{
		{Endpoint: 15, Cluster: 6, ToDevice: "0x00124B00AABBCC00", ToEndpoint: 1}, {Endpoint: 15, Cluster: 8, ToGroup: 100}}}
	if !reflect.DeepEqual(m.Bindings, want) || m.Bindings.Last() {
		t.Errorf("got %+v", m.Bindings)
	}
	if want.Start = 3; !want.Last() || !(BindingReport{Total: 9}).Last() {
		t.Error("the end of the table is not recognized")
	}
	if m := parsed(t, `{"ZbUnbind":{"Device":"0xE1A7","Status":136,"StatusMessage":""}}`); m.Bound == nil || !m.Bound.Removed || !strings.Contains(m.Bound.Problem(), "does not have this binding") {
		t.Errorf("unbind: %+v", m.Bound)
	}
	if m := parsed(t, `{"ZbBind":"Done"}`); m.Bound != nil || m.Results["ZbBind"] != "Done" {
		t.Errorf("only accepted by the bridge: %+v", m)
	}
	for _, payload := range []string{`{"ZbStatus0":{"Device":"0x0000","IEEEAddr":"0x00124B00AABBCC00","TotalDevices":2}}`,
		`{"ZbState":{"Status":40,"IEEEAddr":"0x00124B00AABBCC00","ShortAddr":"0x0000","DeviceType":7}}`} {
		if m := parsed(t, payload); m.Coordinator != "0x00124B00AABBCC00" || m.Announced != nil {
			t.Errorf("bridge address: %+v", m)
		}
	}
	for want, b := range map[string]Binding{
		`{"Cluster":6,"Device":"0x0001","Endpoint":1,"ToEndpoint":1}`:                      {1, 6, 0, "", 1},
		`{"Cluster":6,"Device":"0x0001","Endpoint":1,"ToGroup":7}`:                         {1, 6, 7, "", 0},
		`{"Cluster":6,"Device":"0x0001","Endpoint":1,"ToDevice":"0x0002","ToEndpoint":15}`: {1, 6, 0, "0x000D6F0000000002", 15},
	} {
		if got := Bind("0x0001", b, "0x0002"); got.Name != "ZbBind" || got.Payload != want {
			t.Errorf("got %+v, want %s", got, want)
		}
	}
}
