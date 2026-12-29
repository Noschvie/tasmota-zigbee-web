// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package simbridge

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// Coordinator is the IEEE address of the simulated bridge.
const Coordinator = "0x00124B00AABBCC00"

// Reporting is when a device reports an attribute by itself.
type Reporting struct {
	MinInterval, MaxInterval int
	ReportableChange         *float64 `json:",omitempty"`
}

// Binding is an entry of a binding table, as in the answer to ZbBindState.
type Binding struct {
	Cluster    string
	Endpoint   int
	ToDevice   string `json:",omitempty"`
	ToEndpoint int    `json:",omitempty"`
	ToGroup    int    `json:",omitempty"`
}

// maxReporting is the longest interval the simulated devices support; they use
// it for higher values.
const maxReporting = 43200

// reportingCommand handles the configuration of reports; false if the message
// is another one.
func (b *Bridge) reportingCommand(device *Device, request sendRequest) bool {
	if request.ReadConfig == nil && request.Config == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	words := map[string]any{"Device": device.Short, "Endpoint": request.Endpoint, "LinkQuality": device.LinkQuality}
	if request.Config != nil {
		if device.Reporting == nil {
			device.Reporting = map[string]Reporting{}
		}
		for key, reporting := range request.Config {
			if reporting.MaxInterval == 0xFFFF {
				delete(device.Reporting, key)
				continue
			}
			reporting.MaxInterval = min(reporting.MaxInterval, maxReporting)
			device.Reporting[key] = reporting
		}
		words["ConfigResponse"] = map[string]any{} // devices only name what they refuse
	} else {
		known := map[string]any{}
		for _, id := range request.ReadConfig {
			key := fmt.Sprintf("%04X/%04X", request.Cluster, id)
			if reporting, ok := device.Reporting[key]; ok {
				known[key] = reporting
			} else {
				known[key] = map[string]any{"Status": notFound, "StatusMsg": "NOT_FOUND"}
			}
		}
		words["ReadConfig"] = known
	}
	message, _ := json.Marshal(map[string]any{"ZbReceived": map[string]any{device.Short: words}})
	b.Publish("tele", "SENSOR", string(message), false)
	return true
}

// listBindings sends the binding table in parts of two entries.
func (b *Bridge) listBindings(short string) {
	b.mu.Lock()
	device := b.find(short)
	if device == nil {
		b.mu.Unlock()
		b.result(map[string]string{"ZbBindState": "Unknown device"})
		return
	}
	bindings, silent, unsupported := slices.Clone(device.Bindings), device.Silent, device.NoBindingTable
	b.mu.Unlock()
	b.result(map[string]string{"ZbBindState": "Done"})
	if silent {
		return
	}
	time.Sleep(b.Delay)
	send := func(status, start int, part []Binding) {
		payload, _ := json.Marshal(map[string]any{"ZbBindState": map[string]any{"Device": short, "Status": status, "StatusMsg": "",
			"Total": len(bindings), "Start": start + 1, "Bindings": append([]Binding{}, part...)}})
		b.Publish("tele", "RESULT", string(payload), false)
	}
	if unsupported {
		bindings = nil
		send(0x84, 0, nil)
		return
	}
	const size = 2
	send(0, 0, bindings[:min(size, len(bindings))])
	for start := size; start < len(bindings); start += size {
		send(0, start, bindings[start:min(start+size, len(bindings))])
	}
}

// bind adds or removes a binding.
func (b *Bridge) bind(name, payload string) {
	var request struct {
		Device, ToDevice                       string
		Endpoint, Cluster, ToEndpoint, ToGroup int
	}
	_ = json.Unmarshal([]byte(payload), &request)
	binding := Binding{Cluster: fmt.Sprintf("0x%04X", request.Cluster), Endpoint: request.Endpoint, ToGroup: request.ToGroup, ToEndpoint: request.ToEndpoint}
	b.mu.Lock()
	device, target := b.find(request.Device), b.find(request.ToDevice)
	switch {
	case device == nil:
		b.mu.Unlock()
		b.result(map[string]string{name: "Unknown source device"})
		return
	case request.ToDevice != "" && target == nil:
		b.mu.Unlock()
		b.result(map[string]string{name: "Unknown dest device"})
		return
	case target != nil:
		binding.ToDevice = target.IEEE
	case request.ToGroup == 0:
		binding.ToDevice = Coordinator
	}
	b.mu.Unlock()
	b.result(map[string]string{name: "Done"})
	if device.Silent {
		return
	}
	time.Sleep(b.Delay)
	b.mu.Lock()
	defer b.mu.Unlock()
	at, status := slices.Index(device.Bindings, binding), 0
	switch {
	case name == "ZbUnbind" && at < 0:
		status = 0x88
	case name == "ZbUnbind":
		device.Bindings = slices.Delete(device.Bindings, at, at+1)
	case at < 0:
		device.Bindings = append(device.Bindings, binding)
	}
	message, _ := json.Marshal(map[string]any{name: map[string]any{"Device": device.Short, "Status": status, "StatusMessage": ""}})
	b.Publish("tele", "RESULT", string(message), false)
}
