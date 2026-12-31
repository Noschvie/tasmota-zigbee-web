// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// PageMeta is what the layout needs besides the bridge state.
type PageMeta struct {
	Title        string
	Nav          string // key of the current page
	Events       string // path of the event stream
	Version      string
	AssetVersion string
	Bridges      []BridgeNode // empty if there is only one
}

// NavItem is one page of the top bar.
type NavItem struct {
	Key, Path, Label string
}

// BridgeView is the state of broker and bridge in words.
type BridgeView struct {
	// Name is the device name of the bridge, or its topic without one.
	Name string
	// Hostname and IPAddress are empty while unknown.
	Hostname, IPAddress string
	// WebUI is the address of the Tasmota web interface; empty if there is none.
	WebUI                        string
	BrokerIndicator, BrokerLabel string
	BridgeIndicator, BridgeLabel string
	// NoticeTitle and NoticeText say why devices cannot be switched; empty if they can.
	NoticeTitle, NoticeText string
	OptionsText             string
}

// bridgeLead is the text before the name of the bridge in the heading of a page.
func bridgeLead(page string) string {
	switch page {
	case pageDevices:
		return "Zigbee devices of the bridge"
	case pageGroups:
		return "Groups of the bridge"
	case pageGroup:
		return "Group of the bridge"
	case pageMap:
		return "Zigbee network of the bridge"
	case pagePairing:
		return "New devices for the bridge"
	case pageService:
		return "Connection and commands of the bridge"
	default:
		return "Bridge"
	}
}

func newBridgeView(b state.Bridge) BridgeView {
	view := BridgeView{Name: cmp.Or(b.DeviceName, b.Name), BrokerLabel: "connected", BridgeIndicator: "muted", BridgeLabel: "unknown"}
	view.Hostname, view.IPAddress = b.Network.Hostname, b.Network.IPAddress
	if b.Network.IPAddress != "" && b.Network.WebServer {
		view.WebUI = "http://" + b.Network.IPAddress + "/"
	}
	switch {
	case !b.BrokerConnected && b.BrokerError == "":
		view.BrokerIndicator, view.BrokerLabel = "muted", "connecting"
		view.NoticeTitle, view.NoticeText = "Connecting to the MQTT broker", "Devices can be switched once the connection is up."
	case !b.BrokerConnected:
		view.BrokerIndicator, view.BrokerLabel = "fail", "not connected"
		view.NoticeTitle, view.NoticeText = "No connection to the MQTT broker", "The connection is retried in the background. Reason: "+b.BrokerError
	case b.BrokerError != "":
		view.BrokerIndicator, view.BrokerLabel = "fail", "subscription failed"
		view.NoticeTitle, view.NoticeText = "The MQTT broker refused the subscription", "Check the rights of the MQTT user. Reason: "+b.BrokerError
	case b.Presence == state.Offline:
		view.BridgeIndicator, view.BridgeLabel = "fail", "offline"
		view.NoticeTitle, view.NoticeText = "The Zigbee bridge is offline", "Devices can be switched again when it is back."
	case b.Presence == state.PresenceUnknown:
		view.NoticeTitle, view.NoticeText = "No sign of the Zigbee bridge", "The broker has no online status for the topic "+b.Name+". Check TASMOTA_TOPIC, TASMOTA_FULL_TOPIC and TASMOTA_PREFIXES."
	case b.Problem != "":
		view.BridgeIndicator, view.BridgeLabel = "degraded", "not ready"
		view.NoticeTitle, view.NoticeText = "The Zigbee bridge is not ready", b.Problem
	case !b.Ready:
		view.BridgeIndicator, view.BridgeLabel = "degraded", "reading devices"
		view.NoticeTitle, view.NoticeText = "Reading the devices of the bridge", "This takes a few seconds."
	default:
		view.BridgeIndicator, view.BridgeLabel = "", "online"
	}
	if len(b.Options) > 0 {
		view.OptionsText = strings.Join(b.Options, ", ") + " changes the message format of the bridge. Set it to 0, otherwise devices or values can be missing."
		if len(b.Options) > 1 {
			view.OptionsText = strings.Join(b.Options, ", ") + " change the message format of the bridge. Set them to 0, otherwise devices or values can be missing."
		}
	}
	return view
}

// liveID is the element id of the live region of a page.
const liveID = "live"

// Region is what every live region carries.
type Region struct {
	Bridge BridgeView
	// Revision lets the browser drop a region that is older than its own.
	Revision string
}

func (h *handler) region(snapshot state.Snapshot) Region {
	return Region{Bridge: newBridgeView(snapshot.Bridge), Revision: strconv.FormatUint(snapshot.Revision, 10)}
}

// DevicesView is the device list.
type DevicesView struct {
	Region
	Devices []DeviceView
}

func (h *handler) devicesView() DevicesView {
	snapshot := h.State.Snapshot()
	view := DevicesView{Region: h.region(snapshot)}
	for _, device := range snapshot.Devices {
		view.Devices = append(view.Devices, h.deviceView(device, snapshot.Bridge))
	}
	return view
}

// EmptyText is shown while the table has no rows.
func (v DevicesView) EmptyText() string {
	if v.Bridge.NoticeTitle != "" {
		return "No devices known yet."
	}
	return "The bridge has no paired devices."
}

// DeviceView is a device in the list and on its own page.
type DeviceView struct {
	ID                           string
	Label, Name, Model           string
	ShortAddress, IEEEAddress    string
	StatusIndicator, StatusLabel string
	Signal                       string
	Power                        *bool
	// Switchable is false for devices without the on/off cluster and for
	// battery devices as long as their clusters are unknown.
	Switchable bool
	// Readings are the most important values of sensors in one line.
	Readings string
	CommandView
	Revision string
	SortKey  string
}

func (h *handler) deviceView(d state.Device, b state.Bridge) DeviceView {
	view := DeviceView{
		ID:           d.ID,
		Label:        cmp.Or(d.Name, d.ShortAddress),
		Name:         d.Name,
		Model:        strings.TrimSpace(d.Manufacturer + " " + d.Model),
		ShortAddress: d.ShortAddress, IEEEAddress: d.IEEEAddress,
		StatusIndicator: "muted", StatusLabel: "Unknown",
		Signal:     "–",
		Power:      d.Power,
		Switchable: d.Switchable(),
		Revision:   strconv.FormatUint(d.Revision, 10),
	}
	_, view.Readings = h.readingViews(d)
	view.SortKey = strings.ToLower(view.Label) + " " + d.ID
	view.CommandView = commandView(d.Command, b)
	if d.Reachable != nil {
		view.StatusIndicator, view.StatusLabel = "", "Reachable"
		if !*d.Reachable {
			view.StatusIndicator, view.StatusLabel = "fail", "Not reachable"
			if d.Sleeps() { // it only missed a request, which is normal
				view.StatusIndicator, view.StatusLabel = "muted", "Asleep"
			}
		}
	}
	if d.LinkQuality != nil {
		view.Signal = strconv.Itoa(*d.LinkQuality)
	}
	return view
}

// CommandView is the last command for a device or a group.
type CommandView struct {
	// Locked is true while nothing can be sent.
	Locked, Running bool
	Kind            state.CommandKind
	Error           string
}

func commandView(c state.CommandStatus, b state.Bridge) CommandView {
	running := c.Phase == state.Running
	return CommandView{Locked: running || !b.Controllable(), Running: running, Kind: c.Kind, Error: c.Error}
}

// setProblem shows why a command was not accepted. A running command stays
// visible: it is the reason.
func (c *CommandView) setProblem(kind state.CommandKind, problem string) {
	if problem != "" && !c.Running {
		c.Kind, c.Error = kind, problem
	}
}

func rowID(id string) string { return "device-" + id }

// RowID is the element id of the row.
func (d DeviceView) RowID() string { return rowID(d.ID) }

// Path is the path of the page of the device, or of one of its actions.
func (d DeviceView) Path(action ...string) string {
	return "/devices/" + strings.Join(append([]string{d.ID}, action...), "/")
}

// pressed is the aria-pressed value of the Off or On button.
func pressed(power *bool, on bool) string {
	return strconv.FormatBool(power != nil && *power == on)
}

// PowerProblem is the error in the list, which only has the power switch.
func (d DeviceView) PowerProblem() string {
	if d.Kind == state.Power {
		return d.Error
	}
	return ""
}

// DetailView is the page of one device.
type DetailView struct {
	Region
	ID         string
	Known      bool
	Device     DeviceView
	Brightness *SliderView // nil if the device has none, as far as known
	ColorTemp  *SliderView
	Endpoints  []EndpointView
	// ClustersKnown is false until all endpoints have been described.
	ClustersKnown bool
	Readings      []ReadingView
	Values        []ValueView
	Reporting     []ReportingRow
	Bindings      BindingsView
	// Light is nil if the device is not a lamp.
	Light *LightView
	// Groups are the groups the device belongs to.
	Groups []GroupLink
	// KNX is nil without a KNX gateway, and for devices without functions.
	KNX *KNXView
}

// Title is the name of the device.
func (v DetailView) Title() string { return cmp.Or(v.Device.Label, v.ID) }

// LightView is the lamp type stored in the bridge.
type LightView struct{ Value, Label string }

// lightTypes are the types of Tasmota in words; the index is the type.
var lightTypes = [tasmota.MaxLight + 1]string{"On/off only", "Dimmable", "Dimmable, warm to cool white", "Color",
	"Color and white", "Color, warm to cool white"}

func lightView(d state.Device) *LightView {
	switch {
	case !d.IsLight():
		return nil
	case d.Light == nil:
		return &LightView{Label: "Not set"}
	}
	return &LightView{Value: strconv.Itoa(*d.Light), Label: lightTypes[*d.Light]}
}

// MoreControls reports whether a probe can bring more controls. The lamp type
// has the last word.
func (v DetailView) MoreControls() bool {
	return !v.ClustersKnown && (v.Light == nil || v.Light.Value == "") && (v.Brightness == nil || v.ColorTemp == nil)
}

// SliderView is a value that can be set. It shows the last reported one.
type SliderView struct {
	Kind            state.CommandKind
	Label           string
	Min, Max, Value int
	Known           bool // false: not reported yet
	Low, High       string
	// Mixed describes the values of a group that are not the same.
	Mixed string
}

// Text is the value in words; app.js uses the same words while the slider
// moves (sliderText).
func (s SliderView) Text() string {
	switch {
	case !s.Known:
		return "Not reported yet"
	case s.Mixed != "":
		return s.Mixed
	case s.Kind == state.CT:
		return fmt.Sprintf("%d K (%d mired)", kelvin(s.Value), s.Value)
	}
	return fmt.Sprintf("%d %%", s.Value)
}

// kelvin converts mired, rounded to 10 K.
func kelvin(mired int) int { return int(math.Round(1e5/float64(max(mired, 1)))) * 10 }

// The slider covers the usual range of white lamps (6500 K to 2000 K), and
// more if a device reports it.
const minUsualCT, maxUsualCT = 153, 500

func sliders(d state.Device) (brightness, colorTemp *SliderView) {
	if d.Dimmable() {
		brightness = &SliderView{Kind: state.Dimmer, Label: "Brightness", Max: 100, Low: "0 %", High: "100 %"}
		if d.Dimmer != nil {
			brightness.Known, brightness.Value = true, tasmota.DimmerPercent(*d.Dimmer)
		}
	}
	if d.HasColorTemperature() {
		colorTemp = &SliderView{Kind: state.CT, Label: "Color temperature", Min: minUsualCT, Max: maxUsualCT, Value: 250, Low: "Cool", High: "Warm"}
		if d.CT != nil {
			colorTemp.Known, colorTemp.Value = true, *d.CT
			colorTemp.Min = max(tasmota.MinCT, min(colorTemp.Min, *d.CT))
			colorTemp.Max = min(tasmota.MaxCT, max(colorTemp.Max, *d.CT))
		}
	}
	return brightness, colorTemp
}

// EndpointView is one endpoint with its clusters.
type EndpointView struct {
	Number, Hex   string
	Note          string
	Known         bool
	Input, Output []ClusterView
}

// ClusterView is a cluster with its name, "" if unknown.
type ClusterView struct{ ID, Name string }

func (h *handler) detailView(id string) DetailView {
	snapshot := h.State.Snapshot()
	view := DetailView{Region: h.region(snapshot), ID: id}
	i := slices.IndexFunc(snapshot.Devices, func(d state.Device) bool { return d.ID == id })
	if i < 0 {
		return view
	}
	d := snapshot.Devices[i]
	view.Known, view.Device = true, h.deviceView(d, snapshot.Bridge)
	view.Brightness, view.ColorTemp = sliders(d)
	view.ClustersKnown = d.ClustersKnown()
	view.Readings, _ = h.readingViews(d)
	view.Values = h.valueViews(d)
	view.Reporting = h.reportingRows(d, snapshot.Bridge)
	view.Bindings = h.bindingsView(d, snapshot)
	view.KNX = h.knxView(d)
	view.Light = lightView(d)
	for _, group := range snapshot.Groups {
		if group.Has(id) {
			view.Groups = append(view.Groups, groupLink(group))
		}
	}
	for _, endpoint := range d.Endpoints {
		e := EndpointView{Number: strconv.Itoa(endpoint.ID), Hex: fmt.Sprintf("0x%02X", endpoint.ID)}
		if endpoint.ID == tasmota.EndpointGreenPower {
			e.Note = "Green Power"
		}
		if endpoint.Clusters != nil {
			e.Known, e.Input, e.Output = true, clusterViews(endpoint.Clusters.Input), clusterViews(endpoint.Clusters.Output)
		}
		view.Endpoints = append(view.Endpoints, e)
	}
	return view
}

// PairingView is the pairing page.
type PairingView struct {
	Region
	Open            bool
	SecondsLeft     int
	Locked, Running bool
	Error           string
	Found           []DeviceView
}

func (h *handler) pairingView(problem string) PairingView {
	snapshot := h.State.Snapshot()
	pairing := snapshot.Bridge.Pairing
	view := PairingView{Region: h.region(snapshot), Open: pairing.Open, Running: pairing.Command.Phase == state.Running,
		Error: pairing.Command.Error}
	view.Locked = view.Running || !snapshot.Bridge.Controllable()
	if problem != "" && !view.Running {
		view.Error = problem
	}
	if pairing.Open {
		view.SecondsLeft = max(0, int(math.Ceil(time.Until(pairing.Until).Seconds())))
	}
	for _, id := range pairing.Found { // in the order in which they were found
		for _, device := range snapshot.Devices {
			if device.ID == id {
				view.Found = append(view.Found, h.deviceView(device, snapshot.Bridge))
			}
		}
	}
	return view
}

// ServiceView is the service page.
type ServiceView struct {
	Region
	Topic, DeviceName       string
	Devices                 int
	LastMessage, LastAnswer string
	Running                 string
	// Succeeded also makes the region differ after every command. Otherwise
	// the stream would not replace the answer "Reading…" to a fast reload.
	Waiting, Succeeded, Failed int
	FailureAt, FailureText     string
	Reading, Locked            bool
	Error                      string
	KNX                        *KNXServiceView // nil without a KNX gateway
}

func (h *handler) serviceView(problem string) ServiceView {
	snapshot, stats := h.State.Snapshot(), h.Commands.Stats()
	format := func(t time.Time) string {
		if t.IsZero() {
			return "never"
		}
		return t.In(h.Location).Format("2006-01-02 15:04:05")
	}
	online := snapshot.Bridge.BrokerConnected && snapshot.Bridge.Presence == state.Online
	view := ServiceView{Region: h.region(snapshot), Topic: snapshot.Bridge.Name, DeviceName: cmp.Or(snapshot.Bridge.DeviceName, "–"), Devices: len(snapshot.Devices),
		LastMessage: format(stats.LastMessage), LastAnswer: format(stats.LastAnswer),
		Running: stats.Running, Waiting: stats.Waiting, Succeeded: stats.Succeeded, Failed: stats.Failed,
		Reading: online && stats.Reading, Error: problem}
	view.Locked = !online || view.Reading
	if h.KNX != nil {
		status := h.KNX.Status()
		view.KNX = &KNXServiceView{Indicator: "fail", Label: "not connected", Problem: status.Problem, Linked: status.Linked,
			LastTelegram: format(status.LastTelegram), LastStatus: format(status.LastStatus)}
		if status.Connected {
			view.KNX.Indicator, view.KNX.Label = "", "connected"
		}
	}
	if failure := stats.LastFailure; !failure.At.IsZero() {
		view.FailureAt, view.FailureText = format(failure.At), failure.Command+": "+failure.Error
	}
	return view
}

// CommandsLabel is the state of the queue in words.
func (v ServiceView) CommandsLabel() string {
	if v.Running == "" && v.Waiting == 0 {
		return "Idle"
	}
	return "Working"
}
