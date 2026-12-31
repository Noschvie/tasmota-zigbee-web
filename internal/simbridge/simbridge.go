// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package simbridge is an MQTT broker with a simulated Tasmota Zigbee bridge
// for tests and for development without hardware. Its messages follow the
// Tasmota documentation; recordings of a real bridge replace them later.
package simbridge

import (
	"cmp"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
	"github.com/mochi-mqtt/server/v2/packets"
)

// Device is a simulated Zigbee device.
type Device struct {
	Short, IEEE, Name, Model, Manufacturer string
	Power, Dimmer, CT                      *int
	Endpoints                              []Endpoint
	LinkQuality                            int
	// Silent devices accept commands but never report a value.
	Silent bool
	// Separate devices report the brightness without the power it switches.
	Separate bool
	// Forgotten values are missing in ZbInfo until the device reports one,
	// as after a restart of the bridge.
	Forgotten bool
	// Config is what ZbInfo says about the endpoints, e.g. "L01.2".
	Config []string
	// Values are further values that are reported ("Temperature"); all of them
	// must be known to ZbInfo.
	Values map[string]any
	// Attributes can be read and written, by cluster and number ("0008/0011").
	Attributes map[string]Attribute
	// Groups are the groups the device belongs to, with its scenes by number.
	Groups map[int]map[int]Scene
	// MaxGroups limits the groups; 0 is no limit.
	MaxGroups int
	// Reporting are the configured reports by cluster and number ("0006/0000").
	Reporting map[string]Reporting
	// Bindings are the entries of the binding table.
	Bindings []Binding
	// NoBindingTable is true for devices that do not list their bindings.
	NoBindingTable bool

	moving *movement
}

// Scene is what a device remembers.
type Scene struct{ Power, Dimmer, CT *int }

// Attribute is an attribute that is only reported when it is read.
type Attribute struct {
	Name     string
	Value    any // as sent by the device
	Divider  float64
	ReadOnly bool
}

// Endpoint is an endpoint with its clusters. One without clusters is listed
// by a probe, but not described.
type Endpoint struct {
	ID            int
	Input, Output []string
}

// Bridge is the simulated bridge with its broker.
type Bridge struct {
	Topic string
	// Delay is the time a device needs to answer.
	Delay time.Duration
	// OnOpen is called when the network was opened; nil is allowed.
	OnOpen func()

	server  *mochi.Server
	address string

	mu       sync.Mutex
	devices  []*Device
	options  map[string]string
	mute     bool
	commands []string
	window   time.Duration
	closing  *time.Timer // while the network is open
	// neighbors are the neighbor tables by short address.
	neighbors map[string][]Neighbor
}

// Start listens on address ("127.0.0.1:0" for any port). username and
// password are the only accepted login; both empty accept everyone.
func Start(address, topic, username, password string, devices ...Device) (*Bridge, error) {
	b := &Bridge{server: mochi.New(&mochi.Options{InlineClient: true, Logger: slog.New(slog.DiscardHandler)})}
	var err error
	if username == "" {
		err = b.server.AddHook(new(auth.AllowHook), nil)
	} else {
		err = b.server.AddHook(new(auth.Hook), &auth.Options{Ledger: &auth.Ledger{
			Auth: auth.AuthRules{{Username: auth.RString(username), Password: auth.RString(password), Allow: true}},
		}})
	}
	if err != nil {
		return nil, err
	}
	listener := listeners.NewTCP(listeners.Config{ID: "tcp", Address: address})
	if err := b.server.AddListener(listener); err != nil {
		return nil, err
	}
	if err := b.server.Serve(); err != nil {
		return nil, err
	}
	b.address = listener.Address()
	return b.Another(topic, devices...)
}

// Another starts one more bridge at the same broker.
func (b *Bridge) Another(topic string, devices ...Device) (*Bridge, error) {
	b = &Bridge{Topic: topic, server: b.server, address: b.address, options: map[string]string{}, window: 60 * time.Second}
	for _, device := range devices {
		b.devices = append(b.devices, &device)
	}
	err := b.server.Subscribe("cmnd/"+topic+"/+", 1, func(_ *mochi.Client, _ packets.Subscription, p packets.Packet) {
		name := p.TopicName[strings.LastIndex(p.TopicName, "/")+1:]
		payload := string(p.Payload)
		go b.command(name, payload) // publishing from the callback could block the broker
	})
	if err != nil {
		return nil, err
	}
	b.SetOnline(true)
	return b, nil
}

// Address is the host and port of the broker.
func (b *Bridge) Address() string { return b.address }

// Close stops the broker.
func (b *Bridge) Close() error { return b.server.Close() }

// SetOnline publishes the retained last will.
func (b *Bridge) SetOnline(online bool) {
	text := "Offline"
	if online {
		text = "Online"
	}
	_ = b.server.Publish("tele/"+b.Topic+"/LWT", []byte(text), true, 0)
}

// SetOption sets the answer to the query of a setting, e.g. "SetOption83", "ON"
// or "DeviceName", "Zigbee bridge".
func (b *Bridge) SetOption(name, value string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.options[name] = value
}

// SetMute makes the bridge ignore commands.
func (b *Bridge) SetMute(mute bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.mute = mute
}

// SetWindow changes how long the network stays open.
func (b *Bridge) SetWindow(window time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.window = window
}

// Commands returns the received commands ("ZbSend {…}").
func (b *Bridge) Commands() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.commands...)
}

// Switch changes a device as if someone used its own button.
func (b *Bridge) Switch(short string, power int) {
	b.mu.Lock()
	device := b.find(short)
	device.Power = &power
	b.mu.Unlock()
	b.report(device)
}

// Join adds a device as if it had been paired: it announces itself and is
// then asked for its clusters.
func (b *Bridge) Join(device Device) {
	b.mu.Lock()
	if old := b.find(device.Short); old != nil {
		*old = device
	} else {
		b.devices = append(b.devices, &device)
	}
	b.mu.Unlock()
	b.state(map[string]any{"Status": 34, "IEEEAddr": device.IEEE, "ShortAddr": device.Short, "ParentNetwork": "0x0000"})
	b.state(map[string]any{"Status": 30, "IEEEAddr": device.IEEE, "ShortAddr": device.Short, "PowerSource": true,
		"ReceiveWhenIdle": true, "Security": false})
	b.describe(device)
}

// describe sends the endpoints and clusters of a device.
func (b *Bridge) describe(device Device) {
	hex := func(id int) string { return fmt.Sprintf("0x%02X", id) }
	ids := []string{}
	for _, endpoint := range device.Endpoints {
		ids = append(ids, hex(endpoint.ID))
	}
	b.state(map[string]any{"Status": 32, "ActiveEndpoints": ids})
	for _, endpoint := range device.Endpoints {
		if endpoint.Input != nil {
			b.state(map[string]any{"Status": 33, "Device": device.Short, "Endpoint": hex(endpoint.ID), "ProfileId": "0x0104",
				"DeviceId": "0x0102", "InClusters": endpoint.Input, "OutClusters": endpoint.Output})
		}
	}
}

func (b *Bridge) state(fields map[string]any) {
	payload, _ := json.Marshal(map[string]any{"ZbState": fields})
	b.Publish("tele", "RESULT", string(payload), false)
}

// permitJoin opens or closes the network.
func (b *Bridge) permitJoin(open bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closing != nil {
		b.closing.Stop()
		b.closing = nil
	}
	if !open {
		b.state(map[string]any{"Status": 20, "Message": "Disable Pairing mode"})
		return
	}
	b.closing = time.AfterFunc(b.window, func() { b.permitJoin(false) })
	b.state(map[string]any{"Status": 21, "Message": "Enable Pairing mode for 60 seconds"})
	if b.OnOpen != nil {
		go b.OnOpen()
	}
}

// Publish sends any message as the bridge; kind is stat or tele.
func (b *Bridge) Publish(kind, name, payload string, retained bool) {
	_ = b.server.Publish(kind+"/"+b.Topic+"/"+name, []byte(payload), retained, 0)
}

func (b *Bridge) find(short string) *Device {
	for _, device := range b.devices {
		if device.Short == short {
			device.settle()
			return device
		}
	}
	return nil
}

func (b *Bridge) result(value any) {
	payload, _ := json.Marshal(value)
	b.Publish("stat", "RESULT", string(payload), false)
}

func (b *Bridge) sensor(name string, device *Device, fields map[string]any) {
	fields["Device"] = device.Short
	if device.Name != "" {
		fields["Name"] = device.Name
	}
	suffix := "" // ZbInfo names the endpoint, unless it is 1
	if name == "ZbInfo" && len(device.Endpoints) > 0 && device.Endpoints[0].ID != 1 {
		suffix = strconv.Itoa(device.Endpoints[0].ID)
	}
	for name, value := range map[string]*int{"Power": device.Power, "Dimmer": device.Dimmer, "CT": device.CT} {
		if value != nil {
			fields[name+suffix] = *value
		}
	}
	for name, value := range device.Values {
		fields[name+suffix] = value
	}
	fields["LinkQuality"] = device.LinkQuality
	payload, _ := json.Marshal(map[string]any{name: map[string]any{device.Short: fields}})
	b.Publish("tele", "SENSOR", string(payload), false)
}

// endpoint is the first one, which gets the commands.
func (d *Device) endpoint() int {
	if len(d.Endpoints) == 0 {
		return 1
	}
	return d.Endpoints[0].ID
}

func (b *Bridge) report(device *Device) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sensor("ZbReceived", device, map[string]any{"Endpoint": device.endpoint()})
}

func (b *Bridge) command(name, payload string) {
	b.mu.Lock()
	b.commands = append(b.commands, strings.TrimSpace(name+" "+payload))
	mute, option := b.mute, b.options[name]
	b.mu.Unlock()
	if mute {
		return
	}
	switch {
	case strings.HasPrefix(name, "SetOption"):
		if option == "" {
			option = "OFF"
		}
		b.result(map[string]string{name: option})
	case name == "DeviceName":
		b.result(map[string]string{name: option})
	case name == "Status" && payload == "5":
		b.Publish("stat", "STATUS5", `{"StatusNET":{"Hostname":"tasmota-sim-1234","IPAddress":"192.0.2.10","Gateway":"192.0.2.1","Webserver":2}}`, false)
	case name == "ZbStatus1":
		b.mu.Lock()
		defer b.mu.Unlock()
		list := []map[string]string{}
		for _, device := range b.devices {
			entry := map[string]string{"Device": device.Short}
			if device.Name != "" {
				entry["Name"] = device.Name
			}
			list = append(list, entry)
		}
		b.result(map[string]any{name: list})
	case name == "ZbInfo":
		b.mu.Lock()
		device := b.find(payload)
		if device == nil {
			b.mu.Unlock()
			b.result(map[string]string{name: "Unknown device"})
			return
		}
		endpoints := []int{}
		for _, endpoint := range device.Endpoints {
			endpoints = append(endpoints, endpoint.ID)
		}
		known := *device
		if device.Forgotten {
			known.Power, known.Dimmer, known.CT = nil, nil, nil
		}
		b.sensor(name, &known, map[string]any{"Config": device.Config, "IEEEAddr": device.IEEE, "ModelId": device.Model,
			"Manufacturer": device.Manufacturer, "Endpoints": endpoints, "Reachable": !device.Silent, "LastSeen": 5})
		b.mu.Unlock()
		b.result(map[string]string{name: "Done"})
	case name == "ZbSend":
		b.send(payload)
	case name == "ZbLeave" || name == "ZbForget":
		b.mu.Lock()
		defer b.mu.Unlock()
		known := b.find(payload) != nil
		if name == "ZbForget" {
			b.devices = slices.DeleteFunc(b.devices, func(d *Device) bool { return d.Short == payload })
		}
		b.result(map[string]string{name: map[bool]string{true: "Done", false: "Unknown device"}[known]})
	case name == "ZbName":
		short, text, _ := strings.Cut(payload, ",")
		b.mu.Lock()
		defer b.mu.Unlock()
		device := b.find(short)
		if device == nil {
			b.result(map[string]string{name: "Unknown device"})
			return
		}
		device.Name = text
		b.result(map[string]any{short: map[string]string{"Name": text}})
	case name == "ZbStatus0":
		b.result(map[string]any{name: map[string]any{"Device": "0x0000", "IEEEAddr": Coordinator}})
	case name == "ZbBindState":
		b.listBindings(payload)
	case name == "ZbBind" || name == "ZbUnbind":
		b.bind(name, payload)
	case name == "ZbLight":
		short, light, set := strings.Cut(payload, ",")
		b.mu.Lock()
		defer b.mu.Unlock()
		device := b.find(short)
		switch {
		case device == nil:
			b.result(map[string]string{name: "Unknown device"})
		case set:
			device.Config = []string{fmt.Sprintf("L%02X.%s", device.endpoint(), light)}
			b.result(map[string]string{name: "Done"})
		default:
			fields := map[string]any{"Device": device.Short}
			for _, entry := range device.Config {
				if _, light, ok := strings.Cut(entry, "."); ok && entry[0] == 'L' {
					fields["Light"] = json.Number(light)
				}
			}
			b.result(map[string]any{name: map[string]any{cmp.Or(device.Name, device.Short): fields}})
		}
	case name == "ZbMap":
		b.result(map[string]string{name: "Done"})
		b.sendNeighbors(payload)
	case name == "ZbProbe":
		b.mu.Lock()
		device := b.find(payload)
		if device == nil {
			b.mu.Unlock()
			b.result(map[string]string{name: "Unknown device"})
			return
		}
		described := *device
		b.mu.Unlock()
		b.result(map[string]string{name: "Done"})
		if !described.Silent {
			time.Sleep(b.Delay)
			b.describe(described)
		}
	case name == "ZbPermitJoin":
		b.result(map[string]string{name: "Done"})
		b.permitJoin(payload == "1")
	default:
		b.result(map[string]string{"Command": "Unknown"})
	}
}

func (b *Bridge) send(payload string) {
	var request sendRequest
	if json.Unmarshal([]byte(payload), &request) != nil {
		b.result(map[string]string{"ZbSend": "Invalid JSON"})
		return
	}
	var targets []*Device
	b.mu.Lock()
	if request.Device != "" {
		if device := b.find(request.Device); device != nil {
			targets = append(targets, device)
		}
	} else {
		for _, device := range b.devices {
			if _, member := device.Groups[request.Group]; member {
				targets = append(targets, device)
			}
		}
	}
	// With SetOption116 1 the new value is only sent when it is read.
	quiet := b.options["SetOption116"] == "ON" && request.Read == nil
	b.mu.Unlock()
	if len(targets) == 0 && request.Device != "" {
		b.result(map[string]string{"ZbSend": "Unknown device"})
		return
	}
	b.result(map[string]string{"ZbSend": "Done"})
	time.Sleep(b.Delay)
	for _, device := range targets {
		if !device.Silent {
			b.deliver(device, request, quiet)
		}
	}
}

type sendRequest struct {
	Device string
	Group  int
	Send   any
	Read   any
	Write  map[string]any
	// Reports a device sends by itself.
	ReadConfig []int
	Config     map[string]Reporting

	Endpoint, Cluster int
}

// deliver is what a device does with a message.
func (b *Bridge) deliver(device *Device, request sendRequest, quiet bool) {
	if number, ok := request.Read.(float64); ok {
		b.read(device, fmt.Sprintf("%04X/%04X", request.Cluster, int(number)))
		return
	}
	for key, value := range request.Write {
		b.write(device, key, value)
		return
	}
	if b.reportingCommand(device, request) || b.groupCommand(device, request) {
		return
	}
	b.mu.Lock()
	send, _ := request.Send.(map[string]any)
	raw, _ := request.Send.(string)
	device.move(raw, send)
	for name, value := range send {
		number, isNumber := value.(float64)
		level := int(number)
		switch {
		case name == "Dimmer" && isNumber && device.Dimmer != nil:
			device.Dimmer = &level
			if device.Power != nil { // the brightness also switches
				power := min(level, 1)
				device.Power = &power
			}
		case name == "CT" && isNumber && device.CT != nil:
			level = min(level, MaxCT)
			device.CT = &level
		case name == "Power" && device.Power != nil:
			power := 0
			switch strings.ToLower(fmt.Sprint(value)) {
			case "1", "true", "on":
				power = 1
			case "2", "toggle":
				if *device.Power == 0 {
					power = 1
				}
			}
			device.Power = &power
		}
	}
	device.Forgotten = false
	reported := *device
	if _, dimmed := send["Dimmer"]; dimmed && device.Separate {
		reported.Power = nil
	}
	if read, ok := request.Read.(map[string]any); ok { // only the values that were asked for
		reported.Values = nil
		for name, value := range map[string]**int{"Power": &reported.Power, "Dimmer": &reported.Dimmer, "CT": &reported.CT} {
			if read[name] != true {
				*value = nil
			}
		}
		if reported.Power == nil && reported.Dimmer == nil && reported.CT == nil {
			quiet = true // an unsupported attribute is not reported
		}
	}
	b.mu.Unlock()
	if !quiet {
		b.report(&reported)
	}
}

// read reports an attribute. Without it the bridge stays silent.
func (b *Bridge) read(device *Device, key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	attribute, ok := device.Attributes[key]
	if !ok {
		return
	}
	value := attribute.Value
	if number, ok := value.(float64); ok && attribute.Divider > 0 {
		value = number / attribute.Divider
	}
	payload, _ := json.Marshal(map[string]any{"ZbReceived": map[string]any{device.Short: map[string]any{
		"Device": device.Short, attribute.Name: value, "Endpoint": device.endpoint(), "LinkQuality": device.LinkQuality}}})
	b.Publish("tele", "SENSOR", string(payload), false)
}

// write changes an attribute ("0008/0011%20") and confirms it.
func (b *Bridge) write(device *Device, key string, value any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	key, _, _ = strings.Cut(key, "%")
	attribute, ok := device.Attributes[key]
	status, text := 0, "SUCCESS"
	switch {
	case !ok:
		status, text = 134, "UNSUPPORTED_ATTRIBUTE"
	case attribute.ReadOnly:
		status, text = 136, "READ_ONLY"
	default:
		attribute.Value = value
		device.Attributes[key] = attribute
	}
	payload, _ := json.Marshal(map[string]any{"ZbResponse": map[string]any{"Device": device.Short, "Command": key[:4] + "_04",
		"Status": status, "StatusMessage": text, "Endpoint": device.endpoint(), "LinkQuality": device.LinkQuality}})
	b.Publish("tele", "RESULT", string(payload), false)
}

// MaxCT is the warmest color the simulated devices support; they choose it
// for higher values.
const MaxCT = 500
