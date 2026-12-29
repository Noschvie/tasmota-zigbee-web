// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package tasmota

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Message is one received MQTT message, reduced to what the application
// uses. Everything else is dropped while parsing, in particular the Zigbee
// network key in the answer to ZbConfig (KeyL, KeyH).
type Message struct {
	Kind Kind
	// LWT is the last will: "Online" or "Offline"; empty for other messages.
	LWT string
	// Results are the plain text or number answers by command name, e.g.
	// "ZbSend": "Done" or "SetOption83": "OFF".
	Results map[string]string
	// DeviceList is the answer to ZbStatus1; nil if the message is none.
	DeviceList []DeviceRef
	// Network is the answer to Status 5; nil if the message is none.
	Network *Network
	// Info are devices from ZbInfo.
	Info []DeviceReport
	// Received are attributes reported by devices (ZbReceived).
	Received []DeviceReport
	// Lights are the light types from the answer to ZbLight; Light is nil if
	// the bridge has stored none.
	Lights []DeviceReport
	// Renamed is the answer to ZbName with the stored name.
	Renamed *DeviceRef
	// Announced is a device that joined or came back (ZbState).
	Announced *DeviceReport
	// ActiveEndpoints is the first answer to ZbProbe; nil if the message is
	// none. Tasmota does not say which device it belongs to.
	ActiveEndpoints []int
	// Clusters are the clusters of one endpoint (ZbProbe and pairing).
	Clusters *ClusterReport
	// GroupAnswers are answers of devices about groups and scenes.
	GroupAnswers []GroupAnswer
	// Response is the answer of a device to a command or to a written attribute.
	Response *Response
	// Neighbors is a part of the answer to ZbMap.
	Neighbors *NeighborPart
	// PermitJoin says whether new devices can join now (ZbState).
	PermitJoin *bool
	// Reporting are answers of devices about the reports they send by themselves.
	Reporting []ReportingAnswer
	// Bindings is a part of the binding table of a device (ZbBindState).
	Bindings *BindingReport
	// Bound is the answer of a device to ZbBind or ZbUnbind.
	Bound *BindingAnswer
	// Coordinator is the IEEE address of the bridge, if the message has it.
	Coordinator string
}

// Network is where the bridge can be reached.
type Network struct {
	Hostname string
	// IPAddress is an IPv4 address; empty if the bridge has none.
	IPAddress string
	// WebServer is false if the web interface of Tasmota is switched off.
	WebServer bool
}

// Response is what a device says about a message it got (ZbResponse).
type Response struct {
	ShortAddress string
	Cluster      int
	// Command is the command of the cluster, or the general one if General.
	Command int
	General bool
	Status  int // 0 is success
	Text    string
}

// commandWriteResponse is the general command that confirms written attributes.
const commandWriteResponse = 0x04

// Written reports whether the device has confirmed a written attribute.
func (r Response) Written(cluster int) bool {
	return r.General && r.Command == commandWriteResponse && r.Cluster == cluster && r.Status == 0
}

// Refused reports whether the device has refused a message to a cluster.
func (r Response) Refused(cluster int) bool { return r.Cluster == cluster && r.Status != 0 }

// ClusterReport lists the clusters of one endpoint of a device.
type ClusterReport struct {
	ShortAddress string
	Endpoint     int
	Input        []string // "0x0006"
	Output       []string
}

// Status codes of ZbState.
const (
	statePairingClosed   = 20
	statePairingOpen     = 21
	stateActiveEndpoints = 32
	stateClusters        = 33
)

// DeviceRef is an entry of the device list.
type DeviceRef struct {
	ShortAddress string
	Name         string
}

// DeviceReport is what a message says about a device. Nil and empty values
// were not in the message.
type DeviceReport struct {
	ShortAddress string // "0xE1A7"
	IEEEAddress  string // "0x000D6F00AABBCCDD"
	Name         string
	Model        string
	Manufacturer string
	Endpoints    []int
	Power        *bool
	Dimmer       *int // 0 to 254, see DimmerPercent
	CT           *int // color temperature in mired
	LinkQuality  *int
	Reachable    *bool
	// Values are all reported values, sorted by endpoint and name, also those
	// that have a field here.
	Values []Value
	// Live is true if the device has sent the values just now, false if they
	// are from the memory of the bridge.
	Live bool
	// Light is the light type the bridge has stored: 0 on/off, 1 dimmable,
	// 2 white with color temperature, 3 to 5 color.
	Light *int
}

var (
	shortAddress = regexp.MustCompile(`^0x[0-9A-F]{4}$`)
	ieeeAddress  = regexp.MustCompile(`^0x[0-9A-F]{16}$`)
	clusterID    = regexp.MustCompile(`^0x[0-9A-F]{4}$`)
	// responseCommand is a cluster, a separator and a command.
	responseCommand = regexp.MustCompile(`^([0-9A-F]{4})([_!])([0-9A-F]{2})$`)
	lightConfig     = regexp.MustCompile(`^L(?:[0-9A-F]{2})?\.([0-5])$`)
)

// ValidIEEE reports whether s is an IEEE address as used for device ids.
func ValidIEEE(s string) bool { return ieeeAddress.MatchString(s) }

// normalize returns an address as "0x" and upper case digits, or "" if it is none.
func normalize(address string, format *regexp.Regexp) string {
	if address = upperHex(address); !format.MatchString(address) || strings.Trim(address, "0x") == "" {
		return ""
	}
	return address
}

func upperHex(s string) string {
	if len(s) > 2 && (s[:2] == "0x" || s[:2] == "0X") {
		return "0x" + strings.ToUpper(s[2:])
	}
	return s
}

// Parse reads a message. The error describes the problem without repeating
// the payload, which can contain the network key.
func (t Topics) Parse(topic string, payload []byte) (Message, error) {
	kind, rest := t.Split(topic)
	message := Message{Kind: kind}
	if kind == Unknown {
		return message, fmt.Errorf("not a topic of this bridge")
	}
	if kind == Tele && rest == "LWT" {
		if text := string(payload); text == "Online" || text == "Offline" {
			message.LWT = text
		}
		return message, nil
	}
	if payload = bytes.TrimSpace(payload); len(payload) == 0 || payload[0] != '{' {
		return message, nil // not JSON, e.g. stat/…/POWER
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return message, fmt.Errorf("invalid JSON (%d bytes)", len(payload))
	}
	for name, raw := range fields {
		if text, ok := scalar(raw); ok {
			if message.Results == nil {
				message.Results = map[string]string{}
			}
			message.Results[name] = text
			continue
		}
		switch name {
		case "ZbStatus1":
			message.DeviceList = parseDeviceList(raw)
		case "StatusNET":
			message.Network = parseNetwork(raw)
		case "ZbLight":
			message.Lights = parseLights(raw)
		case "ZbInfo":
			message.Info, _ = parseDevices(raw, false)
		case "ZbReceived":
			message.Received, message.GroupAnswers = parseDevices(raw, true)
			message.Reporting = parseReportings(raw)
		case "ZbBindState":
			message.Bindings = parseBindings(raw)
		case "ZbBind", "ZbUnbind":
			message.Bound = parseBindingAnswer(raw, name == "ZbUnbind")
		case "ZbStatus0":
			message.Coordinator = parseCoordinator(raw)
		case "ZbResponse":
			message.Response = parseResponse(raw)
		case "ZbMap":
			message.Neighbors = parseNeighbors(raw)
		case "ZbState":
			parseState(raw, &message)
		default:
			// {"0x2916":{"Name":"Desk"}}
			var answer struct{ Name *string }
			if short := normalize(name, shortAddress); short != "" && json.Unmarshal(raw, &answer) == nil && answer.Name != nil {
				message.Renamed = &DeviceRef{ShortAddress: short, Name: *answer.Name}
			}
		}
	}
	return message, nil
}

// parseNetwork reads StatusNET. A bridge on a cable has the address 0.0.0.0
// there, and the real one in the part "Ethernet".
func parseNetwork(raw json.RawMessage) *Network {
	type place struct{ Hostname, IPAddress string }
	var status struct {
		place
		Webserver *int
		Ethernet  place
	}
	if json.Unmarshal(raw, &status) != nil {
		return nil
	}
	network := &Network{Hostname: status.Hostname, WebServer: status.Webserver == nil || *status.Webserver != 0}
	for _, p := range []place{status.place, status.Ethernet} {
		if ip, err := netip.ParseAddr(p.IPAddress); err == nil && ip.Is4() && !ip.IsUnspecified() {
			network.Hostname, network.IPAddress = cmp.Or(p.Hostname, network.Hostname), ip.String()
			break
		}
	}
	return network
}

// parseState reads ZbState: pairing, joining devices and the answers to ZbProbe.
func parseState(raw json.RawMessage, message *Message) {
	var state struct {
		Status                      int
		IEEEAddr, ShortAddr, Device string
		ActiveEndpoints             []json.RawMessage
		Endpoint                    json.RawMessage
		InClusters, OutClusters     []string
	}
	if json.Unmarshal(raw, &state) != nil {
		return
	}
	switch state.Status {
	case statePairingClosed, statePairingOpen:
		open := state.Status == statePairingOpen
		message.PermitJoin = &open
	case stateActiveEndpoints:
		message.ActiveEndpoints = parseEndpoints(state.ActiveEndpoints)
	case stateClusters:
		endpoint, ok := parseEndpoint(state.Endpoint)
		if short := normalize(state.Device, shortAddress); ok && short != "" {
			message.Clusters = &ClusterReport{ShortAddress: short, Endpoint: endpoint,
				Input: parseClusters(state.InClusters), Output: parseClusters(state.OutClusters)}
		}
	}
	report := DeviceReport{
		ShortAddress: normalize(state.ShortAddr, shortAddress),
		IEEEAddress:  normalize(state.IEEEAddr, ieeeAddress),
	}
	if report.ShortAddress != "" && report.IEEEAddress != "" {
		message.Announced = &report
	}
	if upperHex(state.ShortAddr) == "0x0000" { // the bridge itself, after its start
		message.Coordinator = report.IEEEAddress
	}
}

// parseResponse reads {"Device":"0xE1A7","Command":"0300_04","Status":0,…}. The
// separator is _ for general commands and ! for those of the cluster. An
// attribute that cannot be written is also answered with "!02".
func parseResponse(raw json.RawMessage) *Response {
	var answer struct {
		Device, Command, StatusMessage string
		Status                         int
	}
	if json.Unmarshal(raw, &answer) != nil {
		return nil
	}
	match := responseCommand.FindStringSubmatch(answer.Command)
	short := normalize(answer.Device, shortAddress)
	if match == nil || short == "" {
		return nil
	}
	cluster, _ := strconv.ParseUint(match[1], 16, 16) // the expression only allows valid numbers
	command, _ := strconv.ParseUint(match[3], 16, 8)
	return &Response{ShortAddress: short, Cluster: int(cluster), Command: int(command), General: match[2] == "_",
		Status: answer.Status, Text: answer.StatusMessage}
}

// parseEndpoint accepts 15 as well as "0x0F": Tasmota uses both.
func parseEndpoint(raw json.RawMessage) (int, bool) {
	text, ok := scalar(raw)
	if !ok {
		return 0, false
	}
	endpoint, err := strconv.ParseUint(text, 0, 8)
	return int(endpoint), err == nil && endpoint > 0
}

// parseEndpoints never returns nil, so that an empty list is a list.
func parseEndpoints(raw []json.RawMessage) []int {
	endpoints := []int{}
	for _, entry := range raw {
		if endpoint, ok := parseEndpoint(entry); ok && !slices.Contains(endpoints, endpoint) {
			endpoints = append(endpoints, endpoint)
		}
	}
	return endpoints
}

func parseClusters(ids []string) []string {
	clusters := []string{}
	for _, id := range ids {
		if id = upperHex(id); clusterID.MatchString(id) {
			clusters = append(clusters, id)
		}
	}
	return clusters
}

// scalar returns strings, numbers and booleans as text.
func scalar(raw json.RawMessage) (string, bool) {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return "", false
	}
	switch v := value.(type) {
	case string:
		return v, true
	case json.Number:
		return v.String(), true
	case bool:
		return strconv.FormatBool(v), true
	}
	return "", false
}

func parseDeviceList(raw json.RawMessage) []DeviceRef {
	var entries []struct{ Device, Name string }
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	list := []DeviceRef{} // not nil: a bridge without devices answers []
	for _, entry := range entries {
		if short := normalize(entry.Device, shortAddress); short != "" {
			list = append(list, DeviceRef{ShortAddress: short, Name: entry.Name})
		}
	}
	return list
}

// parseDevices reads {"0xE1A7":{"Device":"0xE1A7",…}}. The address is taken
// from "Device"; the key can be the device name (SetOption83). live is true for
// ZbReceived and false for ZbInfo.
func parseDevices(raw json.RawMessage, live bool) (reports []DeviceReport, answers []GroupAnswer) {
	var entries map[string]map[string]json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return nil, nil
	}
	for key, fields := range entries {
		text := func(name string) string {
			var s string
			_ = json.Unmarshal(fields[name], &s)
			return s
		}
		report := DeviceReport{
			ShortAddress: normalize(text("Device"), shortAddress),
			IEEEAddress:  normalize(text("IEEEAddr"), ieeeAddress),
			Name:         text("Name"),
			Model:        text("ModelId"),
			Manufacturer: text("Manufacturer"),
			LinkQuality:  parseNumber(fields["LinkQuality"], 254),
			Live:         live,
		}
		if report.ShortAddress == "" {
			report.ShortAddress = normalize(key, shortAddress)
		}
		if report.ShortAddress == "" {
			continue
		}
		var endpoints []json.RawMessage
		if json.Unmarshal(fields["Endpoints"], &endpoints) == nil {
			report.Endpoints = parseEndpoints(endpoints)
		}
		values := fields
		if live {
			endpoint, _ := parseEndpoint(fields["Endpoint"])
			report.Values = liveValues(fields, endpoint)
			if answer := parseGroupAnswer(fields, report.ShortAddress, endpoint); answer != nil {
				answers = append(answers, *answer)
			}
		} else {
			report.Values, values = storedInfo(fields, report.Endpoints)
		}
		report.Power = parsePower(values["Power"])
		report.Dimmer = parseNumber(values["Dimmer"], maxDimmer)
		report.CT = parseNumber(values["CT"], 65534)
		var config []string
		if json.Unmarshal(fields["Config"], &config) == nil {
			report.Light = parseLight(config)
		}
		var reachable bool
		if fields["Reachable"] != nil && json.Unmarshal(fields["Reachable"], &reachable) == nil {
			report.Reachable = &reachable
		}
		reports = append(reports, report)
	}
	return reports, answers
}

// noValues are fields of ZbReceived that are not attributes of the device.
var noValues = []string{"Device", "Name", "Endpoint", "Group", "LinkQuality", "RGB", "RGBb"}

// zoneBits are values Tasmota only reports while they are set.
var zoneBits = map[string]uint64{"Tamper": 0x04, "BatteryLow": 0x08}

func liveValues(fields map[string]json.RawMessage, endpoint int) []Value {
	var values []Value
	for name, raw := range fields {
		if text, ok := scalar(raw); ok && !slices.Contains(noValues, name) && !answerNames.MatchString(name) && valueAllowed(name, text) {
			values = append(values, Value{Endpoint: endpoint, Name: name, Text: text})
		}
	}
	for _, source := range []string{"ZoneStatus", "ZoneStatusChange"} {
		text, _ := scalar(fields[source])
		status, err := strconv.ParseUint(text, 10, 16)
		for name, bit := range zoneBits {
			if _, reported := fields[name]; err == nil && !reported && status&bit == 0 {
				values = append(values, Value{Endpoint: endpoint, Name: name, Text: "0"})
			}
		}
	}
	return sortValues(values)
}

// storedInfo returns the values in ZbInfo, and those of the first endpoint by
// name: commands go to that one.
func storedInfo(fields map[string]json.RawMessage, endpoints []int) ([]Value, map[string]json.RawMessage) {
	var values []Value
	first, from := map[string]json.RawMessage{}, map[string]int{}
	for key, raw := range fields {
		name, endpoint, ok := storedValue(key, endpoints)
		if !ok {
			continue
		}
		if known, exists := from[name]; !exists || slices.Index(endpoints, endpoint) < slices.Index(endpoints, known) {
			first[name], from[name] = raw, endpoint
		}
		if text, ok := scalar(raw); ok && valueAllowed(name, text) {
			values = append(values, Value{Endpoint: endpoint, Name: name, Text: text})
		}
	}
	return sortValues(values), first
}

func sortValues(values []Value) []Value {
	slices.SortFunc(values, func(a, b Value) int {
		return cmp.Or(cmp.Compare(a.Endpoint, b.Endpoint), cmp.Compare(a.Name, b.Name))
	})
	values = slices.CompactFunc(values, func(a, b Value) bool { return a.Endpoint == b.Endpoint && a.Name == b.Name })
	return values[:min(len(values), maxValues)]
}

// parseLight finds the light type in the "Config" of ZbInfo, e.g. 2 in
// ["O01","L01.2"] (endpoint 1). Of several lights the highest type counts.
func parseLight(config []string) *int {
	var light *int
	for _, entry := range config {
		if match := lightConfig.FindStringSubmatch(entry); match != nil {
			if value := int(match[1][0] - '0'); light == nil || value > *light {
				light = &value
			}
		}
	}
	return light
}

// parseLights reads {"Desk":{"Device":"0xE1A7","Light":1,"Power":0,…}}. Only
// the type counts, the values are the same as in ZbInfo.
func parseLights(raw json.RawMessage) []DeviceReport {
	var entries map[string]struct {
		Device string
		Light  json.RawMessage
	}
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	var reports []DeviceReport
	for key, entry := range entries {
		if short := cmp.Or(normalize(entry.Device, shortAddress), normalize(key, shortAddress)); short != "" {
			reports = append(reports, DeviceReport{ShortAddress: short, Light: parseNumber(entry.Light, MaxLight)})
		}
	}
	return reports
}

// parsePower accepts 0 and 1 as well as false and true: Tasmota uses both.
func parsePower(raw json.RawMessage) *bool {
	var on bool
	switch string(bytes.TrimSpace(raw)) {
	case "1", "true":
		on = true
	case "0", "false":
	default:
		return nil
	}
	return &on
}

// parseNumber returns nil for values above limit: Zigbee uses the highest
// value of a type (255 or 65535) for "unknown".
func parseNumber(raw json.RawMessage, limit int) *int {
	var value *int
	if raw == nil || json.Unmarshal(raw, &value) != nil || value == nil || *value < 0 || *value > limit {
		return nil
	}
	return value
}
