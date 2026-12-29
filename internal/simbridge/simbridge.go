// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package simbridge is an MQTT broker with a simulated Tasmota Zigbee bridge
// for tests and for development without hardware. Its messages follow the
// Tasmota documentation; recordings of a real bridge replace them later.
package simbridge

import (
	"encoding/json"
	"fmt"
	"log/slog"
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
	// Forgotten values are missing in ZbInfo until the device reports one,
	// as after a restart of the bridge.
	Forgotten bool
	// Config is what ZbInfo says about the endpoints, e.g. "L01.2".
	Config []string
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
}

// Start listens on address ("127.0.0.1:0" for any port). username and
// password are the only accepted login; both empty accept everyone.
func Start(address, topic, username, password string, devices ...Device) (*Bridge, error) {
	b := &Bridge{Topic: topic, options: map[string]string{}, window: 60 * time.Second}
	for _, device := range devices {
		b.devices = append(b.devices, &device)
	}
	b.server = mochi.New(&mochi.Options{InlineClient: true, Logger: slog.New(slog.DiscardHandler)})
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
	err = b.server.Subscribe("cmnd/"+topic+"/+", 1, func(_ *mochi.Client, _ packets.Subscription, p packets.Packet) {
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
	if device.Power != nil {
		fields["Power"] = *device.Power
	}
	if device.Dimmer != nil {
		fields["Dimmer"] = *device.Dimmer
	}
	if device.CT != nil {
		fields["CT"] = *device.CT
	}
	fields["LinkQuality"] = device.LinkQuality
	payload, _ := json.Marshal(map[string]any{name: map[string]any{device.Short: fields}})
	b.Publish("tele", "SENSOR", string(payload), false)
}

func (b *Bridge) report(device *Device) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sensor("ZbReceived", device, map[string]any{"Endpoint": 1})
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
	var request struct {
		Device string
		Send   map[string]any
		Read   map[string]bool
	}
	if json.Unmarshal([]byte(payload), &request) != nil {
		b.result(map[string]string{"ZbSend": "Invalid JSON"})
		return
	}
	b.mu.Lock()
	device := b.find(request.Device)
	// With SetOption116 1 the new value is only sent when it is read.
	quiet := b.options["SetOption116"] == "ON" && request.Read == nil
	b.mu.Unlock()
	if device == nil {
		b.result(map[string]string{"ZbSend": "Unknown device"})
		return
	}
	b.result(map[string]string{"ZbSend": "Done"})
	if device.Silent {
		return
	}
	time.Sleep(b.Delay)
	b.mu.Lock()
	for name, value := range request.Send {
		number, isNumber := value.(float64)
		level := int(number)
		switch {
		case name == "Dimmer" && isNumber:
			device.Dimmer = &level
		case name == "CT" && isNumber:
			level = min(level, MaxCT)
			device.CT = &level
		case name == "Power":
			power := 0
			switch strings.ToLower(fmt.Sprint(value)) {
			case "1", "true", "on":
				power = 1
			case "2", "toggle":
				if device.Power == nil || *device.Power == 0 {
					power = 1
				}
			}
			device.Power = &power
		}
	}
	device.Forgotten = false
	reported := *device
	if request.Read != nil { // only the values that were asked for
		for name, value := range map[string]**int{"Power": &reported.Power, "Dimmer": &reported.Dimmer, "CT": &reported.CT} {
			if !request.Read[name] {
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

// MaxCT is the warmest color the simulated devices support; they choose it
// for higher values.
const MaxCT = 500
