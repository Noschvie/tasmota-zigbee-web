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
	Power                                  *int
	LinkQuality                            int
	// Silent devices accept commands but never report a value.
	Silent bool
}

// Bridge is the simulated bridge with its broker.
type Bridge struct {
	Topic string
	// Delay is the time a device needs to answer.
	Delay time.Duration

	server  *mochi.Server
	address string

	mu       sync.Mutex
	devices  []*Device
	options  map[string]string
	mute     bool
	commands []string
}

// Start listens on address ("127.0.0.1:0" for any port). username and
// password are the only accepted login; both empty accept everyone.
func Start(address, topic, username, password string, devices ...Device) (*Bridge, error) {
	b := &Bridge{Topic: topic, options: map[string]string{}}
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

// SetOption sets the answer to an option query, e.g. "SetOption83", "ON".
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
	case name == "ZbStatus1":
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
		device := b.find(payload)
		if device == nil {
			b.result(map[string]string{name: "Unknown device"})
			return
		}
		b.mu.Lock()
		b.sensor(name, device, map[string]any{"IEEEAddr": device.IEEE, "ModelId": device.Model,
			"Manufacturer": device.Manufacturer, "Endpoints": []int{1}, "Reachable": !device.Silent, "LastSeen": 5})
		b.mu.Unlock()
		b.result(map[string]string{name: "Done"})
	case name == "ZbSend":
		b.send(payload)
	default:
		b.result(map[string]string{"Command": "Unknown"})
	}
}

func (b *Bridge) send(payload string) {
	var request struct {
		Device string
		Send   map[string]any
	}
	if json.Unmarshal([]byte(payload), &request) != nil {
		b.result(map[string]string{"ZbSend": "Invalid JSON"})
		return
	}
	device := b.find(request.Device)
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
	power := 0
	switch strings.ToLower(fmt.Sprint(request.Send["Power"])) {
	case "1", "true", "on":
		power = 1
	case "2", "toggle":
		if device.Power == nil || *device.Power == 0 {
			power = 1
		}
	}
	device.Power = &power
	b.mu.Unlock()
	b.report(device)
}
