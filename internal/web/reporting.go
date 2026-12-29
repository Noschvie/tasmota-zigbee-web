// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/noschvie/tasmota-zigbee-web/internal/commands"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// ReportingRow says when a device reports an attribute by itself.
type ReportingRow struct {
	Key, ButtonID string // "15/0006/0000"
	Name          string
	Endpoint      string
	// Interval is empty as long as there is no configuration; Text says why.
	Interval, Change, Text string
	// Unbound is true if the device has no binding that sends the reports to
	// the bridge.
	Unbound  bool
	Editable bool
	At       string
}

func targetKey(t tasmota.Target) string {
	return fmt.Sprintf("%d/%04X/%04X", t.Endpoint, t.Cluster, t.ID)
}

func (h *handler) reportingRows(d state.Device, b state.Bridge) []ReportingRow {
	var rows []ReportingRow
	for _, r := range d.Reportable() {
		attribute, _ := r.Attribute()
		row := ReportingRow{Key: targetKey(r.Target), Name: attribute.Name, Endpoint: strconv.Itoa(r.Endpoint), Editable: true}
		row.ButtonID = "reporting-" + strings.ReplaceAll(row.Key, "/", "-")
		known, ok := d.FindReporting(r.Target)
		if ok {
			row.At = h.reportedAt(known.At)
		}
		switch {
		case !ok:
			row.Text = "Not read yet"
		case known.Unsupported():
			row.Text, row.Editable = "Not supported by the device", false
		case known.Off():
			row.Text = "Off"
		case known.Status != 0:
			row.Text = fmt.Sprintf("Refused with status 0x%02X", known.Status)
		default:
			row.Interval, row.Change = intervalText(known.Min, known.Max), changeText(attribute, known.Change)
			row.Unbound = b.IEEEAddress != "" && d.Bindings != nil && !d.Bindings.Unsupported &&
				!slices.ContainsFunc(d.Bindings.List, func(binding tasmota.Binding) bool {
					return binding.Endpoint == r.Endpoint && binding.Cluster == r.Cluster && toBridge(binding, b)
				})
		}
		rows = append(rows, row)
	}
	return rows
}

func intervalText(shortest, longest int) string {
	if longest == 0 {
		return "After a change, at most every " + duration(shortest)
	}
	return duration(shortest) + " to " + duration(longest)
}

func duration(seconds int) string {
	switch {
	case seconds >= 3600 && seconds%3600 == 0:
		return fmt.Sprintf("%d h", seconds/3600)
	case seconds >= 60 && seconds%60 == 0:
		return fmt.Sprintf("%d min", seconds/60)
	}
	return fmt.Sprintf("%d s", seconds)
}

// unitOf is the unit in which an attribute is reported, "" if it has none.
func unitOf(name string) string {
	switch name {
	case "Dimmer", "Hue", "Sat":
		return "of 254"
	case "CT":
		return "mired"
	case "PIHeatingDemand", "CurrentPositionLiftPercentage":
		return "%"
	}
	if i := slices.IndexFunc(readings, func(r reading) bool { return r.name == name }); i >= 0 {
		return readings[i].unit
	}
	return ""
}

func changeText(a tasmota.Attribute, change float64) string {
	if !a.Number() || change == 0 {
		return "Every change"
	}
	return strings.TrimSpace(numberText(change) + " " + unitOf(a.Name))
}

// numberText leaves out what the 32 bit floats of the bridge add.
func numberText(value float64) string { return strconv.FormatFloat(value, 'g', 6, 32) }

// ReportingForm are the fields for one attribute.
type ReportingForm struct {
	Key, Name, Endpoint string
	Min, Max, Change    string
	Number              bool
	Unit                string
	Off                 bool
	Suggested           bool // the values are not from the device
}

func (h *handler) reportingForm(w http.ResponseWriter, r *http.Request) {
	device, _, ok := h.State.Device(r.PathValue("device"))
	if !ok {
		h.render(w, r, http.StatusNotFound, dialogProblem("This device is no longer known to the bridge."))
		return
	}
	key := r.URL.Query().Get("attribute")
	all := device.Reportable()
	i := slices.IndexFunc(all, func(s tasmota.Reporting) bool { return targetKey(s.Target) == key })
	if i < 0 {
		h.render(w, r, http.StatusNotFound, dialogProblem("The device does not have this attribute any more."))
		return
	}
	values := all[i]
	attribute, _ := values.Attribute()
	form := ReportingForm{Key: key, Name: attribute.Name, Endpoint: strconv.Itoa(values.Endpoint), Number: attribute.Number(),
		Unit: unitOf(attribute.Name), Suggested: true}
	if known, ok := device.FindReporting(values.Target); ok {
		form.Off = known.Off()
		if known.Status == 0 && !form.Off {
			values, form.Suggested = known.Reporting, false
		}
	}
	form.Min, form.Max, form.Change = strconv.Itoa(values.Min), strconv.Itoa(values.Max), numberText(values.Change)
	h.render(w, r, http.StatusOK, reportingFields(form))
}

func (h *handler) setReporting(id string, form url.Values) error {
	target, err := attributeTarget(form)
	if err != nil {
		return err
	}
	var r tasmota.Reporting
	if form.Get("reports") == "off" {
		r, err = tasmota.NoReporting(target)
	} else {
		r, err = tasmota.NewReporting(target, form.Get("min"), form.Get("max"), form.Get("change"))
	}
	if err != nil {
		return fmt.Errorf("%w: %w", commands.ErrInvalid, err)
	}
	return h.Commands.SetReporting(id, r)
}

// BindingsView is the binding table of a device.
type BindingsView struct {
	Read, Unsupported bool
	At                string
	Rows              []BindingRow
}

// BindingRow is one binding. Item identifies it in a form; it is empty if the
// bridge cannot remove it, because it does not know the target.
type BindingRow struct {
	Item, ButtonID          string
	Cluster, ClusterID      string
	Endpoint                string
	Target, Path, TargetSub string
	Label                   string
}

func toBridge(b tasmota.Binding, bridge state.Bridge) bool {
	return b.ToGroup == 0 && b.ToDevice != "" && b.ToDevice == bridge.IEEEAddress
}

func (h *handler) bindingsView(d state.Device, snapshot state.Snapshot) BindingsView {
	if d.Bindings == nil {
		return BindingsView{}
	}
	view := BindingsView{Read: true, Unsupported: d.Bindings.Unsupported, At: h.reportedAt(d.Bindings.At)}
	for i, b := range d.Bindings.List {
		id := fmt.Sprintf("0x%04X", b.Cluster)
		row := BindingRow{ButtonID: "unbind-" + strconv.Itoa(i), Cluster: cmp.Or(clusterNames[id], "Cluster "+id), ClusterID: id,
			Endpoint: strconv.Itoa(b.Endpoint), TargetSub: "Endpoint " + strconv.Itoa(b.ToEndpoint)}
		source := fmt.Sprintf("%d/%04X/", b.Endpoint, b.Cluster)
		switch {
		case b.ToGroup != 0:
			row.Item, row.Target, row.TargetSub = source+groupTarget(b.ToGroup), "Group "+strconv.Itoa(b.ToGroup), ""
			if i := slices.IndexFunc(snapshot.Groups, func(g state.Group) bool { return g.ID == b.ToGroup }); i >= 0 {
				link := groupLink(snapshot.Groups[i])
				row.Target, row.Path, row.TargetSub = link.Label, link.Path, "Group "+link.Number
			}
		case toBridge(b, snapshot.Bridge):
			row.Item, row.Target = source+bridgeTarget(b.ToEndpoint), "The bridge"
		default:
			row.Target = "Unknown device"
			row.TargetSub = strings.TrimSpace(b.ToDevice + " · " + row.TargetSub)
			if i := slices.IndexFunc(snapshot.Devices, func(d state.Device) bool { return d.Complete() && d.ID == b.ToDevice }); i >= 0 {
				target := h.deviceView(snapshot.Devices[i], snapshot.Bridge)
				row.Item, row.Target, row.Path = source+deviceTarget(b.ToDevice, b.ToEndpoint), target.Label, target.Path()
				row.TargetSub = "Endpoint " + strconv.Itoa(b.ToEndpoint)
			}
		}
		row.Label = row.Cluster + " to " + row.Target
		view.Rows = append(view.Rows, row)
	}
	return view
}

// The targets of bindings as they are used in forms.
func groupTarget(id int) string        { return fmt.Sprintf("group/%d", id) }
func bridgeTarget(endpoint int) string { return fmt.Sprintf("bridge/%d", endpoint) }
func deviceTarget(id string, endpoint int) string {
	return fmt.Sprintf("%s/%d", id, endpoint)
}

// Choice is a list of options with headings.
type Choice struct {
	Label   string
	Options []AttributeOption
}

// BindingForm are the sources and targets of a new binding.
type BindingForm struct {
	Sources, Targets []Choice
	ClustersKnown    bool
}

// unboundClusters are left out as sources: they have nothing to report and no
// commands that make sense with a binding.
var unboundClusters = []string{"0x0000", "0x0003", state.ClusterGroups, "0x000A", "0x0019", "0x0021", "0x1000"}

func bindingForm(d state.Device, snapshot state.Snapshot) BindingForm {
	form := BindingForm{ClustersKnown: d.ClustersKnown()}
	for _, endpoint := range d.Endpoints {
		if endpoint.ID == tasmota.EndpointGreenPower {
			continue
		}
		clusters := state.Clusters{Input: []string{clusterOnOff, clusterLevel, clusterColor}}
		if endpoint.Clusters != nil {
			clusters = *endpoint.Clusters
		}
		for _, side := range []struct {
			label string
			ids   []string
		}{{"reports its values", clusters.Input}, {"sends commands", clusters.Output}} {
			choice := Choice{Label: fmt.Sprintf("Endpoint %d · %s", endpoint.ID, side.label)}
			for _, id := range side.ids {
				if !slices.Contains(unboundClusters, id) {
					choice.Options = append(choice.Options, AttributeOption{Value: fmt.Sprintf("%d/%s", endpoint.ID, id[2:]),
						Label: strings.TrimSpace(clusterNames[id] + " " + id)})
				}
			}
			if len(choice.Options) > 0 {
				form.Sources = append(form.Sources, choice)
			}
		}
	}
	form.Targets = []Choice{{Label: "Bridge", Options: []AttributeOption{{Value: bridgeTarget(1), Label: "The bridge"}}}}
	groups, devices := Choice{Label: "Groups"}, Choice{Label: "Devices"}
	for _, group := range snapshot.Groups {
		groups.Options = append(groups.Options, AttributeOption{Value: groupTarget(group.ID), Label: groupLink(group).Label})
	}
	for _, target := range snapshot.Devices {
		if !target.Complete() || target.ID == d.ID {
			continue
		}
		label := cmp.Or(target.Name, target.ShortAddress)
		endpoints := []int{}
		for _, endpoint := range target.Endpoints {
			if endpoint.ID != tasmota.EndpointGreenPower {
				endpoints = append(endpoints, endpoint.ID)
			}
		}
		if len(endpoints) == 0 {
			endpoints = []int{1}
		}
		for _, endpoint := range endpoints {
			devices.Options = append(devices.Options, AttributeOption{Value: deviceTarget(target.ID, endpoint), Label: fmt.Sprintf("%s (endpoint %d)", label, endpoint)})
		}
	}
	for _, choice := range []Choice{groups, devices} {
		if len(choice.Options) > 0 {
			form.Targets = append(form.Targets, choice)
		}
	}
	return form
}

func (h *handler) bindForm(w http.ResponseWriter, r *http.Request) {
	snapshot := h.State.Snapshot()
	i := slices.IndexFunc(snapshot.Devices, func(d state.Device) bool { return d.ID == r.PathValue("device") })
	if i < 0 {
		h.render(w, r, http.StatusNotFound, dialogProblem("This device is no longer known to the bridge."))
		return
	}
	h.render(w, r, http.StatusOK, bindingFields(bindingForm(snapshot.Devices[i], snapshot)))
}

// parseBinding reads "15/0006/bridge/1", "15/0006/group/7" or
// "15/0006/0x000D6F00AABBCCDD/1".
func parseBinding(text string) (b tasmota.Binding, err error) {
	invalid := fmt.Errorf("%w: choose a cluster and a target", commands.ErrInvalid)
	parts := strings.Split(text, "/")
	if len(parts) != 4 {
		return b, invalid
	}
	endpoint, err1 := strconv.ParseUint(parts[0], 10, 8)
	cluster, err2 := strconv.ParseUint(parts[1], 16, 16)
	number, err3 := strconv.ParseUint(parts[3], 10, 16)
	if err1 != nil || err2 != nil || err3 != nil || number == 0 {
		return b, invalid
	}
	b = tasmota.Binding{Endpoint: int(endpoint), Cluster: int(cluster)}
	switch {
	case parts[2] == "group":
		b.ToGroup = int(number)
	case parts[2] == "bridge":
		b.ToEndpoint = int(number)
	case tasmota.ValidIEEE(parts[2]):
		b.ToDevice, b.ToEndpoint = parts[2], int(number)
	default:
		return b, invalid
	}
	return b, nil
}

func (h *handler) bind(id string, form url.Values) error {
	b, err := parseBinding(form.Get("source") + "/" + form.Get("target"))
	if err != nil {
		return err
	}
	return h.Commands.Bind(id, b)
}

func (h *handler) unbind(id string, form url.Values) error {
	b, err := parseBinding(form.Get("binding"))
	if err != nil {
		return err
	}
	return h.Commands.Unbind(id, b)
}
