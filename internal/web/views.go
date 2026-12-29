// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"strconv"
	"strings"

	"github.com/noschvie/tasmota-zigbee-web/internal/state"
)

// PageMeta is what the layout needs besides the bridge state.
type PageMeta struct {
	Title        string
	Nav          string // key of the current page
	Version      string
	AssetVersion string
}

// NavItem is one page of the top bar.
type NavItem struct {
	Key, Path, Label string
}

// BridgeView is the state of broker and bridge in words.
type BridgeView struct {
	Name                         string
	BrokerIndicator, BrokerLabel string
	BridgeIndicator, BridgeLabel string
	// NoticeTitle and NoticeText say why devices cannot be switched; empty if they can.
	NoticeTitle, NoticeText string
	OptionsText             string
}

func newBridgeView(b state.Bridge) BridgeView {
	view := BridgeView{Name: b.Name, BrokerLabel: "connected", BridgeIndicator: "muted", BridgeLabel: "unknown"}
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

// DevicesView is the device page.
type DevicesView struct {
	Bridge  BridgeView
	Devices []DeviceView
}

// EmptyText is shown while the table has no rows.
func (v DevicesView) EmptyText() string {
	if v.Bridge.NoticeTitle != "" {
		return "No devices known yet."
	}
	return "The bridge has no paired devices."
}

// DeviceView is one table row.
type DeviceView struct {
	ID                           string
	Label, Model                 string
	ShortAddress, IEEEAddress    string
	StatusIndicator, StatusLabel string
	Signal                       string
	Power                        *bool
	Locked, Running              bool
	Error                        string
	Revision                     string
	SortKey                      string
	CSRFToken                    string
}

func (h *handler) deviceView(d state.Device, b state.Bridge) DeviceView {
	view := DeviceView{
		ID:           d.ID,
		Label:        cmp.Or(d.Name, d.ShortAddress),
		Model:        strings.TrimSpace(d.Manufacturer + " " + d.Model),
		ShortAddress: d.ShortAddress, IEEEAddress: d.IEEEAddress,
		StatusIndicator: "muted", StatusLabel: "Unknown",
		Signal:    "–",
		Power:     d.Power,
		Running:   d.Command.Phase == state.Running,
		Error:     d.Command.Error,
		Revision:  strconv.FormatUint(d.Revision, 10),
		CSRFToken: h.csrfToken,
	}
	view.SortKey = strings.ToLower(view.Label) + " " + d.ID
	view.Locked = view.Running || !b.Controllable()
	if d.Reachable != nil {
		view.StatusIndicator, view.StatusLabel = "", "Reachable"
		if !*d.Reachable {
			view.StatusIndicator, view.StatusLabel = "fail", "Not reachable"
		}
	}
	if d.LinkQuality != nil {
		view.Signal = strconv.Itoa(*d.LinkQuality)
	}
	return view
}

func rowID(id string) string { return "device-" + id }

// RowID is the element id of the row.
func (d DeviceView) RowID() string { return rowID(d.ID) }

// PowerPath is the path of the power action.
func (d DeviceView) PowerPath() string { return "/devices/" + d.ID + "/power" }

// Pressed is the aria-pressed value of the Off or On button.
func (d DeviceView) Pressed(on bool) string {
	return strconv.FormatBool(d.Power != nil && *d.Power == on)
}
