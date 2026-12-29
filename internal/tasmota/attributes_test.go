// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package tasmota

import (
	"fmt"
	"strings"
	"testing"
)

func texts(values []Value) string {
	var list []string
	for _, v := range values {
		list = append(list, fmt.Sprintf("%d:%s=%s", v.Endpoint, v.Name, v.Text))
	}
	return strings.Join(list, " ")
}

// ZbInfo names the endpoint of a stored value, unless it is 1.
func TestParseStoredValues(t *testing.T) {
	for name, test := range map[string]struct {
		fields, want string
		dimmer       int
	}{
		"endpoint 1":            {`"Endpoints":[1],"Dimmer":30,"Temperature":21.5`, "1:Dimmer=30 1:Temperature=21.5", 30},
		"endpoint 15":           {`"Endpoints":[15,242],"Dimmer15":40`, "15:Dimmer=40", 40},
		"older version":         {`"Endpoints":[15],"Dimmer":50`, "15:Dimmer=50", 50},
		"first endpoint counts": {`"Endpoints":[11,12],"Dimmer12":60,"Dimmer11":70`, "11:Dimmer=70 12:Dimmer=60", 70},
		"digits in the name":    {`"Endpoints":[1,2],"Dimmer":80,"CO2":400`, "1:CO2=400 1:Dimmer=80", 80},
		"no values":             {`"Endpoints":[1],"Dimmer":90,"LastSeen":5,"ModelId":"x"`, "1:Dimmer=90", 90},
	} {
		t.Run(name, func(t *testing.T) {
			info := parse(t, "tele/bridge/SENSOR", `{"ZbInfo":{"0x0001":{"Device":"0x0001",`+test.fields+`}}}`).Info
			if len(info) != 1 || info[0].Live || texts(info[0].Values) != test.want || info[0].Dimmer == nil || *info[0].Dimmer != test.dimmer {
				t.Errorf("%+v", info)
			}
		})
	}
}

func TestParseLiveValues(t *testing.T) {
	for name, test := range map[string]struct{ fields, want string }{
		"sensor":        {`"Temperature":21.72,"Endpoint":1,"LinkQuality":80`, "1:Temperature=21.72"},
		"unknown":       {`"0008/00FF":7,"Endpoint":2`, "2:0008/00FF=7"},
		"no endpoint":   {`"Humidity":40`, "0:Humidity=40"},
		"no attributes": {`"0006!01":"","RGB":"FFFFFF","Endpoint":1`, ""},
		"keys":          {`"GPSharedSecurityKey":"aa","0021/0020":"bb","ThermostatKeypadLockout":1,"Endpoint":1`, "1:ThermostatKeypadLockout=1"},
		"nested":        {`"Odd":{"a":1},"Endpoint":1`, ""},
		"too long":      {`"ModelId":"` + strings.Repeat("x", 300) + `","Endpoint":1`, ""},
		"zone ok":       {`"ZoneStatusChange":1,"Contact":1,"Endpoint":1`, "1:BatteryLow=0 1:Contact=1 1:Tamper=0 1:ZoneStatusChange=1"},
		"battery low":   {`"ZoneStatusChange":8,"BatteryLow":1,"Endpoint":1`, "1:BatteryLow=1 1:Tamper=0 1:ZoneStatusChange=8"},
	} {
		t.Run(name, func(t *testing.T) {
			got := parse(t, "tele/bridge/SENSOR", `{"ZbReceived":{"0x0001":{"Device":"0x0001",`+test.fields+`}}}`).Received
			if len(got) != 1 || !got[0].Live || texts(got[0].Values) != test.want {
				t.Errorf("%+v", got)
			}
		})
	}
}

func TestParseResponse(t *testing.T) {
	response := func(command string, status int) *Response {
		return parse(t, "tele/bridge/RESULT", fmt.Sprintf(
			`{"ZbResponse":{"Device":"0x0001","Command":"%s","Status":%d,"StatusMessage":"X","Endpoint":1}}`, command, status)).Response
	}
	if r := response("0008_04", 0); r == nil || !r.Written(8) || r.Written(6) || r.Refused(8) || r.ShortAddress != "0x0001" {
		t.Errorf("written: %+v", r)
	}
	if r := response("0008!02", 134); r == nil || r.Written(8) || !r.Refused(8) || r.Refused(6) || r.Text != "X" {
		t.Errorf("refused: %+v", r)
	}
	if r := response("0008!04", 0); r == nil || r.Written(8) {
		t.Errorf("command of the cluster: %+v", r)
	}
	if r := response("nonsense", 0); r != nil {
		t.Errorf("nonsense: %+v", r)
	}
}

func TestTargets(t *testing.T) {
	for _, target := range []Target{{0, 6, 0}, {241, 6, 0}, {1, -1, 0}, {1, 0x10000, 0}, {1, 6, 0x10000}, {1, 0x21, 0}} {
		if target.Check() == nil {
			t.Errorf("%v is allowed", target)
		}
	}
	onLevel, unknown := Target{15, 8, 0x11}, Target{15, 8, 0xFF}
	if onLevel.Check() != nil || onLevel.Label() != "OnLevel" || unknown.Label() != "0008/00FF" {
		t.Errorf("labels %s, %s", onLevel.Label(), unknown.Label())
	}
	find := func(target Target, endpoint int, name string) bool {
		_, ok := target.Find(DeviceReport{Values: []Value{{endpoint, name, "1"}}})
		return ok
	}
	for name, got := range map[string]bool{
		"name":                !find(onLevel, 15, "OnLevel"),
		"numbers":             !find(onLevel, 0, "0008/0011"),
		"other endpoint":      find(onLevel, 1, "OnLevel"),
		"other attribute":     find(onLevel, 15, "Dimmer"),
		"new name":            !find(unknown, 15, "NewName"),
		"name of another":     find(unknown, 15, "Dimmer"),
		"numbers of another":  find(unknown, 15, "0008/00FE"),
		"numbers of this one": !find(unknown, 15, "0008/00FF"),
	} {
		if got {
			t.Errorf("%s: wrong answer", name)
		}
	}
}

func TestNewWrite(t *testing.T) {
	const cluster = `{"Device":"0x0001","Endpoint":1,"Write":{`
	for name, test := range map[string]struct {
		target   Target
		dataType int
		value    string
		payload  string // or
		problem  string
	}{
		"number":        {Target{1, 8, 0x11}, 0, " 100 ", `"0008/0011%20":100`, ""},
		"hexadecimal":   {Target{1, 8, 0x11}, 0, "0x0F", `"0008/0011%20":15`, ""},
		"with unit":     {Target{1, 0x201, 0x12}, 0, "21.5", `"0201/0012%29":2150`, ""},
		"unknown":       {Target{1, 0xFC00, 1}, 0x21, "500", `"FC00/0001%21":500`, ""},
		"bool":          {Target{1, 0xFC00, 1}, 0x10, "on", `"FC00/0001%10":1`, ""},
		"text":          {Target{1, 0xFC00, 1}, 0x42, "a<b", `"FC00/0001%42":"a<b"`, ""},
		"read only":     {Target{1, 6, 0}, 0, "1", "", "can only be read"},
		"no type":       {Target{1, 0xFC00, 1}, 0, "1", "", "data type"},
		"out of range":  {Target{1, 8, 0x11}, 0, "256", "", "between 0 and 255"},
		"no number":     {Target{1, 8, 0x11}, 0, "x", "", "must be a number"},
		"not a number":  {Target{1, 8, 0x11}, 0, "NaN", "", "must be a number"},
		"fraction":      {Target{1, 8, 0x11}, 0, "1.5", "", "whole number"},
		"too fine":      {Target{1, 0x201, 0x12}, 0, "21.555", "", "multiple of 0.01"},
		"not exact":     {Target{1, 0xFC00, 1}, 0x23, "16777217", "", "exactly"},
		"long text":     {Target{1, 0xFC00, 1}, 0x42, strings.Repeat("ä", 17), "", "longer than 32"},
		"control":       {Target{1, 0xFC00, 1}, 0x42, "a\nb", "", "text"},
		"security keys": {Target{1, 0x21, 1}, 0x20, "1", "", "security keys"},
		"no bool":       {Target{1, 0xFC00, 1}, 0x10, "2", "", "0 or 1"},
	} {
		t.Run(name, func(t *testing.T) {
			w, err := NewWrite(test.target, test.dataType, test.value)
			if test.problem != "" {
				if err == nil || !strings.Contains(err.Error(), test.problem) {
					t.Errorf("error = %v", err)
				}
				return
			}
			if err != nil || w.Command("0x0001") != (Command{"ZbSend", cluster + test.payload + "}}"}) {
				t.Errorf("%+v, %v", w.Command("0x0001"), err)
			}
		})
	}

	w, _ := NewWrite(Target{1, 0x201, 0x12}, 0, "21.5")
	if !w.Comparable() || !w.Matches(Value{Text: "21.50"}) || w.Matches(Value{Text: "21"}) || w.Matches(Value{Text: "x"}) {
		t.Error("the reported value is compared wrongly")
	}
	if w, _ := NewWrite(Target{1, 0xFC00, 1}, 0x21, "5"); w.Comparable() {
		t.Error("the conversion of an unknown attribute is not known")
	}
}

func TestReadAndRemoveCommands(t *testing.T) {
	for got, want := range map[Command]Command{
		ReadAttribute("0x0001", Target{15, 8, 17}): {"ZbSend", `{"Cluster":8,"Device":"0x0001","Endpoint":15,"Read":17}`},
		Leave("0x0001"):  {"ZbLeave", "0x0001"},
		Forget("0x0001"): {"ZbForget", "0x0001"},
	} {
		if got != want {
			t.Errorf("%+v, want %+v", got, want)
		}
	}
}
