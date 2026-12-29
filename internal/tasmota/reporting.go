// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package tasmota

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A device sends its values by itself if it has a reporting configuration for
// the attribute and a binding that says to whom. Both are kept by the device;
// the bridge only passes on the questions and answers.

// Reporting is when a device reports an attribute by itself.
type Reporting struct {
	Target
	// Status is not 0 if the device has no configuration for the attribute.
	Status int
	// Min is the shortest and Max the longest time between two reports in
	// seconds. With Max 0 there is no report without a change, with
	// ReportingOff there is none at all.
	Min, Max int
	// Change is the smallest change that is reported, in the unit of the value;
	// 0 for values that are no numbers.
	Change float64
}

// ReportingOff as the longest time switches the reports off.
const ReportingOff = 0xFFFF

// Status codes of the Zigbee Cluster Library for attributes without reports;
// statusNotFound means that there is no configuration.
const (
	statusUnsupportedAttribute = 0x86
	statusUnreportable         = 0x8C
)

// Off reports whether the device is known to send no reports.
func (r Reporting) Off() bool {
	return r.Status == statusNotFound || r.Status == 0 && r.Max == ReportingOff
}

// Unsupported reports whether the device cannot report the attribute.
func (r Reporting) Unsupported() bool {
	return r.Status == statusUnsupportedAttribute || r.Status == statusUnreportable
}

// Same reports whether a device does what was requested. The bridge calculates
// with 32 bit floats.
func (r Reporting) Same(requested Reporting) bool {
	if requested.Off() {
		return r.Off()
	}
	return r.Status == 0 && r.Min == requested.Min && r.Max == requested.Max &&
		math.Abs(r.Change-requested.Change) <= 0.001*max(1, requested.Change)
}

// reportable are the attributes that are worth reporting, with a suggestion.
var reportable = []Reporting{
	{Target: Target{0, 0x0001, 0x0020}, Min: 3600, Max: 14400, Change: 0.1},
	{Target: Target{0, 0x0001, 0x0021}, Min: 3600, Max: 14400, Change: 5},
	{Target: Target{0, 0x0006, 0x0000}, Min: 1, Max: 3600},
	{Target: Target{0, 0x0008, 0x0000}, Min: 1, Max: 3600, Change: 5},
	{Target: Target{0, 0x0102, 0x0008}, Min: 1, Max: 14400, Change: 1},
	{Target: Target{0, 0x0201, 0x0000}, Min: 60, Max: 600, Change: 0.5},
	{Target: Target{0, 0x0201, 0x0008}, Min: 60, Max: 600, Change: 10},
	{Target: Target{0, 0x0201, 0x0012}, Min: 60, Max: 600, Change: 0.5},
	{Target: Target{0, 0x0300, 0x0000}, Min: 1, Max: 3600, Change: 5},
	{Target: Target{0, 0x0300, 0x0001}, Min: 1, Max: 3600, Change: 5},
	{Target: Target{0, 0x0300, 0x0003}, Min: 1, Max: 3600, Change: 100},
	{Target: Target{0, 0x0300, 0x0004}, Min: 1, Max: 3600, Change: 100},
	{Target: Target{0, 0x0300, 0x0007}, Min: 1, Max: 3600, Change: 5},
	{Target: Target{0, 0x0300, 0x0008}, Min: 1, Max: 3600},
	{Target: Target{0, 0x0400, 0x0000}, Min: 10, Max: 3600, Change: 5},
	{Target: Target{0, 0x0402, 0x0000}, Min: 30, Max: 3600, Change: 0.5},
	{Target: Target{0, 0x0403, 0x0000}, Min: 30, Max: 3600, Change: 1},
	{Target: Target{0, 0x0405, 0x0000}, Min: 30, Max: 3600, Change: 1},
	{Target: Target{0, 0x0406, 0x0000}, Min: 10, Max: 3600},
	{Target: Target{0, 0x040D, 0x0000}, Min: 60, Max: 3600, Change: 50},
	{Target: Target{0, 0x0500, 0x0002}, Min: 1, Max: 3600},
	{Target: Target{0, 0x0B04, 0x0505}, Min: 30, Max: 3600, Change: 5},
	{Target: Target{0, 0x0B04, 0x0508}, Min: 10, Max: 3600, Change: 50},
	{Target: Target{0, 0x0B04, 0x050B}, Min: 10, Max: 3600, Change: 5},
}

// SuggestedReporting returns the attributes that can be reported, with a usual
// configuration. Their endpoint is 0.
func SuggestedReporting() []Reporting { return slices.Clone(reportable) }

// Number reports whether the value is one that changes in steps. Only those
// have a smallest change; others are reported with every change.
func (a Attribute) Number() bool {
	return a.Type >= 0x20 && a.Type <= 0x2F || a.Type >= 0x38 && a.Type <= 0x3A
}

// NewReporting checks a configuration as typed by a user.
func NewReporting(t Target, shortest, longest, change string) (Reporting, error) {
	attribute, err := reportableAttribute(t)
	if err != nil {
		return Reporting{}, err
	}
	r := Reporting{Target: t}
	for _, interval := range []struct {
		name, text string
		value      *int
	}{{"shortest", shortest, &r.Min}, {"longest", longest, &r.Max}} {
		seconds, err := strconv.Atoi(strings.TrimSpace(interval.text))
		if err != nil || seconds < 0 || seconds >= ReportingOff {
			return Reporting{}, fmt.Errorf("the %s time must be between 0 and %d seconds", interval.name, ReportingOff-1)
		}
		*interval.value = seconds
	}
	if r.Max != 0 && r.Min > r.Max {
		return Reporting{}, errors.New("the shortest time must not be greater than the longest time")
	}
	if !attribute.Number() {
		return r, nil
	}
	if r.Change, err = parseInput(attribute.Type, change); err != nil {
		return Reporting{}, errors.New("the change must be a number")
	}
	limit := float64(math.MaxFloat32)
	if i := slices.IndexFunc(DataTypes, func(d DataType) bool { return d.ID == attribute.Type }); i >= 0 {
		limit = DataTypes[i].max / float64(attribute.Divider)
	}
	if r.Change < 0 || r.Change > limit {
		return Reporting{}, fmt.Errorf("the change must be between 0 and %s", formatNumber(limit))
	}
	if raw := r.Change * float64(attribute.Divider); attribute.Type != typeFloat && math.Abs(raw-math.Round(raw)) > 1e-6 {
		return Reporting{}, fmt.Errorf("the change must be a multiple of %s", formatNumber(1/float64(attribute.Divider)))
	}
	return r, nil
}

// NoReporting is the configuration that switches the reports off.
func NoReporting(t Target) (Reporting, error) {
	_, err := reportableAttribute(t)
	return Reporting{Target: t, Max: ReportingOff}, err
}

func reportableAttribute(t Target) (Attribute, error) {
	if err := t.Check(); err != nil {
		return Attribute{}, err
	}
	attribute, _ := t.Attribute()
	if !slices.ContainsFunc(reportable, func(r Reporting) bool { return r.Cluster == t.Cluster && r.ID == t.ID }) {
		return Attribute{}, errors.New("reports of this attribute cannot be set up here")
	}
	return attribute, nil
}

// MaxReportingRead is how many attributes are read at once, so that the answer
// fits into one Zigbee message.
const MaxReportingRead = 6

// ReadReporting asks a device for the configuration of attributes of one
// cluster of an endpoint.
func ReadReporting(short string, endpoint, cluster int, ids []int) Command {
	return zbSendFields(map[string]any{"Device": short, "Endpoint": endpoint, "Cluster": cluster, "ReadConfig": ids})
}

// Command sends the configuration to a device.
func (r Reporting) Command(short string) Command {
	fields := map[string]any{"MinInterval": r.Min, "MaxInterval": r.Max}
	if attribute, _ := r.Attribute(); attribute.Number() {
		fields["ReportableChange"] = r.Change
	}
	return zbSendFields(map[string]any{"Device": short, "Endpoint": r.Endpoint, "Config": map[string]any{r.key(): fields}})
}

// ReportingAnswer is what a device says about its configuration.
type ReportingAnswer struct {
	ShortAddress string
	// Known are the configurations the device was asked for.
	Known []Reporting
	// Changed is the answer to a new configuration. The device names only what
	// it has refused: Status is 0 if it has accepted everything.
	Changed bool
	Status  int
	Text    string
}

var attributeKey = regexp.MustCompile(`^([0-9A-F]{4})/([0-9A-F]{4})$`)

// parseReporting reads the fields ReadConfig and ConfigResponse of ZbReceived;
// nil if there are none.
func parseReporting(fields map[string]json.RawMessage, short string, endpoint int) *ReportingAnswer {
	type status struct {
		Status    int
		StatusMsg string
	}
	answer := &ReportingAnswer{ShortAddress: short}
	var changed map[string]status
	if raw, ok := fields["ConfigResponse"]; ok && json.Unmarshal(raw, &changed) == nil {
		answer.Changed = true
		for _, name := range slices.Sorted(maps.Keys(changed)) {
			if s := changed[name]; s.Status != 0 {
				answer.Status, answer.Text = s.Status, s.StatusMsg
			}
		}
		return answer
	}
	var known map[string]struct {
		status
		DirectionReceived        bool
		MinInterval, MaxInterval int64
		ReportableChange         json.RawMessage
	}
	raw, ok := fields["ReadConfig"]
	if !ok || json.Unmarshal(raw, &known) != nil {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(known)) {
		match, entry := attributeKey.FindStringSubmatch(name), known[name]
		if match == nil || entry.DirectionReceived {
			continue
		}
		cluster, _ := strconv.ParseUint(match[1], 16, 16) // the expression only allows valid numbers
		id, _ := strconv.ParseUint(match[2], 16, 16)
		// 65535 is reported as a negative number or as 4294967295.
		interval := func(seconds int64) int {
			if seconds < 0 || seconds > ReportingOff {
				return ReportingOff
			}
			return int(seconds)
		}
		r := Reporting{Target: Target{endpoint, int(cluster), int(id)}, Status: entry.Status,
			Min: interval(entry.MinInterval), Max: interval(entry.MaxInterval)}
		_ = json.Unmarshal(entry.ReportableChange, &r.Change) // may be missing or null
		answer.Known = append(answer.Known, r)
	}
	return answer
}

// Binding is an entry in the binding table of a device: messages of a cluster
// go to the target without an address in the message.
type Binding struct {
	Endpoint, Cluster int
	// The target is a group, or else an endpoint of a device (IEEE address).
	// Without both it is the bridge.
	ToGroup    int
	ToDevice   string
	ToEndpoint int
}

// BindingReport is a part of the binding table of a device.
type BindingReport struct {
	ShortAddress string
	Status       int
	// Total is the size of the whole table, Start the number of the first
	// entry in this part, counted from 1.
	Total, Start int
	Bindings     []Binding
}

// Last reports whether this is the end of the table. Until then the bridge
// asks for the next part by itself.
func (r BindingReport) Last() bool {
	return len(r.Bindings) == 0 || r.Start-1+len(r.Bindings) >= r.Total
}

// StatusNotSupported is the answer of a device that does not tell its bindings.
const StatusNotSupported = 0x84

// BindingAnswer says whether a device has added or removed a binding.
type BindingAnswer struct {
	ShortAddress string
	Removed      bool // the answer to Unbind
	Status       int  // 0 is success
}

// Problem describes the status, "" for success.
func (a BindingAnswer) Problem() string {
	switch a.Status {
	case 0:
		return ""
	case 0x82:
		return "the device does not have this endpoint"
	case StatusNotSupported:
		return "the device does not support bindings"
	case 0x88:
		return "the device does not have this binding"
	case 0x8C:
		return "the binding table of the device is full"
	case 0x8D:
		return "the device does not permit it"
	}
	return fmt.Sprintf("the device refused it with status 0x%02X", a.Status)
}

// ListBindings asks a device for its binding table.
func ListBindings(short string) Command { return Command{Name: "ZbBindState", Payload: short} }

// Bind adds a binding to a device, Unbind removes it. The bridge must know the
// target; toShort is its short address, if it is a device.
func Bind(short string, b Binding, toShort string) Command {
	return bindCommand("ZbBind", short, b, toShort)
}

// Unbind is described at Bind.
func Unbind(short string, b Binding, toShort string) Command {
	return bindCommand("ZbUnbind", short, b, toShort)
}

func bindCommand(name, short string, b Binding, toShort string) Command {
	fields := map[string]any{"Device": short, "Endpoint": b.Endpoint, "Cluster": b.Cluster}
	switch {
	case b.ToGroup != 0:
		fields["ToGroup"] = b.ToGroup
	default:
		if b.ToDevice != "" {
			fields["ToDevice"] = toShort
		}
		fields["ToEndpoint"] = b.ToEndpoint
	}
	return Command{Name: name, Payload: zbSendFields(fields).Payload}
}

// BridgeAddress asks the bridge for its own IEEE address.
func BridgeAddress() Command { return Command{Name: "ZbStatus0"} }

func parseCoordinator(raw json.RawMessage) string {
	var answer struct{ IEEEAddr string }
	_ = json.Unmarshal(raw, &answer)
	return normalize(answer.IEEEAddr, ieeeAddress)
}

func parseBindings(raw json.RawMessage) *BindingReport {
	var answer struct {
		Device               string
		Status, Total, Start int
		Bindings             []struct {
			Cluster              string
			Endpoint, ToEndpoint int
			ToDevice             string
			ToGroup              int
		}
	}
	if json.Unmarshal(raw, &answer) != nil {
		return nil
	}
	report := &BindingReport{ShortAddress: normalize(answer.Device, shortAddress), Status: answer.Status,
		Total: answer.Total, Start: answer.Start}
	if report.ShortAddress == "" {
		return nil
	}
	for _, entry := range answer.Bindings {
		cluster, _ := strconv.ParseUint(entry.Cluster, 0, 16)
		report.Bindings = append(report.Bindings, Binding{Endpoint: entry.Endpoint, Cluster: int(cluster),
			ToGroup: entry.ToGroup, ToDevice: normalize(entry.ToDevice, ieeeAddress), ToEndpoint: entry.ToEndpoint})
	}
	return report
}

func parseBindingAnswer(raw json.RawMessage, removed bool) *BindingAnswer {
	var answer struct {
		Device string
		Status int
	}
	short := ""
	if json.Unmarshal(raw, &answer) == nil {
		short = normalize(answer.Device, shortAddress)
	}
	if short == "" {
		return nil
	}
	return &BindingAnswer{ShortAddress: short, Removed: removed, Status: answer.Status}
}

// parseReportings reads the reporting answers in ZbReceived.
func parseReportings(raw json.RawMessage) []ReportingAnswer {
	var entries map[string]map[string]json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	var answers []ReportingAnswer
	for key, fields := range entries {
		var device string
		_ = json.Unmarshal(fields["Device"], &device)
		short := normalize(cmp.Or(device, key), shortAddress)
		endpoint, _ := parseEndpoint(fields["Endpoint"])
		if answer := parseReporting(fields, short, endpoint); answer != nil && short != "" {
			answers = append(answers, *answer)
		}
	}
	return answers
}
