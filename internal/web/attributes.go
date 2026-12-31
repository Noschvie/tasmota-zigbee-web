// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/commands"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// reading says how a value of a sensor is shown.
type reading struct {
	name, label string
	unit        string // of a number
	// off and on are the words for 0 and other values; empty for numbers.
	off, on string
	// short is false for values that the device list leaves out.
	short bool
}

// readings are the values of sensors, in the order in which they are shown.
var readings = []reading{
	{name: "Temperature", label: "Temperature", unit: "°C", short: true},
	{name: "LocalTemperature", label: "Room temperature", unit: "°C", short: true},
	{name: "OccupiedHeatingSetpoint", label: "Target temperature", unit: "°C"},
	{name: "Humidity", label: "Humidity", unit: "%", short: true},
	{name: "Pressure", label: "Air pressure", unit: "hPa", short: true},
	{name: "CO2", label: "CO₂", unit: "ppm", short: true},
	{name: "Illuminance", label: "Illuminance", short: true}, // devices disagree about the unit
	{name: "Occupancy", label: "Motion", off: "No motion", on: "Motion", short: true},
	{name: "Contact", label: "Contact", off: "Closed", on: "Open", short: true},
	{name: "Water", label: "Water", off: "Dry", on: "Water detected", short: true},
	{name: "Fire", label: "Smoke", off: "No smoke", on: "Smoke detected", short: true},
	{name: "CO", label: "Carbon monoxide", off: "No CO", on: "CO detected", short: true},
	{name: "Movement", label: "Vibration", off: "No vibration", on: "Vibration", short: true},
	{name: "GlassBreak", label: "Glass", off: "Intact", on: "Glass broken", short: true},
	{name: "ActivePower", label: "Power consumption", unit: "W", short: true},
	{name: "RMSVoltage", label: "Mains voltage", unit: "V"},
	{name: "Tamper", label: "Housing", off: "Closed", on: "Tampered with"},
	{name: "BatteryPercentage", label: "Battery", unit: "%"},
	{name: "BatteryVoltage", label: "Battery voltage", unit: "V"},
	{name: "BatteryLow", label: "Battery state", off: "OK", on: "Low"},
}

// housingAttribute is the contact in the housing of the Sonoff models below.
// Tasmota has no name for it. The attribute belongs to the manufacturer: in other
// models the same number means something else, e.g. in the valve TRVZB.
const housingAttribute = "FC11/2000"

var housingModels = []string{"SNZB-04P", "SNZB-04PR2", "SNZT-04P"}

// attribute returns the name of the attribute with the reading of a device.
// The housing models do not use the tamper bit of the zone status for it, so
// that bit is left out (as in Zigbee2MQTT); it would always say "Closed".
func (r reading) attribute(d state.Device) string {
	if r.name == "Tamper" && slices.Contains(housingModels, d.Model) {
		return housingAttribute
	}
	return r.name
}

// text returns the value in words, "" if it is no number.
func (r reading) text(value string) string {
	number, err := strconv.ParseFloat(value, 64)
	switch {
	case err != nil:
		return ""
	case r.on != "" && number == 0:
		return r.off
	case r.on != "":
		return r.on
	}
	return strings.TrimSpace(value + " " + r.unit)
}

// ReadingView is a value of a sensor.
type ReadingView struct{ Label, Text, At string }

// readingViews returns the values of the sensors of a device, and the most
// important ones in one line.
func (h *handler) readingViews(d state.Device) (views []ReadingView, summary string) {
	var short []string
	for _, r := range readings {
		var found []state.Value
		name := r.attribute(d)
		for _, value := range d.Values {
			if value.Name == name && r.text(value.Text) != "" {
				found = append(found, value)
			}
		}
		for _, value := range found {
			view := ReadingView{Label: r.label, Text: r.text(value.Text), At: h.reportedAt(value.At)}
			if len(found) > 1 {
				view.Label += fmt.Sprintf(" (endpoint %d)", value.Endpoint)
			}
			views = append(views, view)
			if r.short {
				short = append(short, view.Text)
			}
		}
	}
	return views, strings.Join(short[:min(len(short), 4)], " · ")
}

func (h *handler) reportedAt(at time.Time) string {
	if at.IsZero() {
		return "Stored in the bridge"
	}
	return at.In(h.Location).Format("2006-01-02 15:04:05")
}

// ValueView is a reported value of any attribute.
type ValueView struct{ Name, Text, Endpoint, At string }

func (h *handler) valueViews(d state.Device) []ValueView {
	var views []ValueView
	for _, value := range d.Values {
		view := ValueView{Name: value.Name, Text: value.Text, Endpoint: "–", At: h.reportedAt(value.At)}
		if value.Endpoint != 0 {
			view.Endpoint = strconv.Itoa(value.Endpoint)
		}
		views = append(views, view)
	}
	return views
}

// otherAttribute is the choice of an attribute that is not in the list.
const otherAttribute = "other"

// AttributeChoice is the list of attributes in a dialog.
type AttributeChoice struct {
	Write  bool
	Groups []AttributeGroup
	// Endpoint is suggested for an attribute that is not in the list.
	Endpoint string
	// ClustersKnown is false if the list contains guesses.
	ClustersKnown bool
}

// AttributeGroup is a cluster of an endpoint.
type AttributeGroup struct {
	Label   string
	Options []AttributeOption
}

// AttributeOption is an attribute; Value is "15/0008/0011".
type AttributeOption struct{ Value, Label string }

// usualClusters are offered for an endpoint whose clusters are unknown.
var usualClusters = []string{"0x0000", "0x0001", clusterOnOff, clusterLevel, clusterColor}

func attributeChoice(d state.Device, write bool) AttributeChoice {
	choice := AttributeChoice{Write: write, Endpoint: "1", ClustersKnown: d.ClustersKnown()}
	first := true
	for _, endpoint := range d.Endpoints {
		if endpoint.ID == tasmota.EndpointGreenPower {
			continue
		}
		if first {
			choice.Endpoint, first = strconv.Itoa(endpoint.ID), false
		}
		clusters := usualClusters
		if endpoint.Clusters != nil {
			clusters = endpoint.Clusters.Input
		}
		for _, cluster := range clusters {
			group := AttributeGroup{Label: fmt.Sprintf("Endpoint %d · %s", endpoint.ID, clusterNames[cluster])}
			for _, a := range tasmota.ClusterAttributes(cluster) {
				if write && !a.Writable {
					continue
				}
				option := AttributeOption{Value: fmt.Sprintf("%d/%04X/%04X", endpoint.ID, a.Cluster, a.ID), Label: a.Name}
				for _, value := range d.Values {
					if value.Endpoint == endpoint.ID && value.Name == a.Name {
						option.Label += " (" + value.Text + ")"
					}
				}
				group.Options = append(group.Options, option)
			}
			if len(group.Options) > 0 {
				choice.Groups = append(choice.Groups, group)
			}
		}
	}
	return choice
}

// attributeForm answers with the fields of a dialog. They depend on the
// clusters and are therefore loaded when the dialog opens.
func (h *handler) attributeForm(write bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		device, _, ok := h.State.Device(r.PathValue("device"))
		if !ok {
			h.render(w, r, http.StatusNotFound, dialogProblem("This device is no longer known to the bridge."))
			return
		}
		h.render(w, r, http.StatusOK, attributeFields(attributeChoice(device, write)))
	}
}

// attributeTarget reads the chosen attribute from a form.
func attributeTarget(form url.Values) (tasmota.Target, error) {
	invalid := func(text string) (tasmota.Target, error) {
		return tasmota.Target{}, fmt.Errorf("%w: %s", commands.ErrInvalid, text)
	}
	parts := strings.Split(form.Get("attribute"), "/")
	if form.Get("attribute") == otherAttribute {
		parts = []string{form.Get("endpoint"), form.Get("cluster"), form.Get("id")}
	}
	if len(parts) != 3 {
		return invalid("choose an attribute")
	}
	endpoint, err := strconv.ParseUint(strings.TrimSpace(parts[0]), 10, 8)
	if err != nil {
		return invalid("the endpoint must be between 1 and 240")
	}
	var numbers [2]int
	for i, name := range []string{"cluster", "attribute"} {
		number, err := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(parts[i+1])), "0x"), 16, 16)
		if err != nil {
			return invalid("the " + name + " must be a hexadecimal number like 0x0008")
		}
		numbers[i] = int(number)
	}
	return tasmota.Target{Endpoint: int(endpoint), Cluster: numbers[0], ID: numbers[1]}, nil
}

func (h *handler) readAttribute(id string, form url.Values) error {
	target, err := attributeTarget(form)
	if err != nil {
		return err
	}
	return h.Commands.ReadAttribute(id, target)
}

func (h *handler) writeAttribute(id string, form url.Values) error {
	target, err := attributeTarget(form)
	if err != nil {
		return err
	}
	dataType, _ := strconv.Atoi(form.Get("type")) // 0 is refused, if it is needed
	write, err := tasmota.NewWrite(target, dataType, form.Get("value"))
	if err != nil {
		return fmt.Errorf("%w: %w", commands.ErrInvalid, err)
	}
	return h.Commands.WriteAttribute(id, write)
}
