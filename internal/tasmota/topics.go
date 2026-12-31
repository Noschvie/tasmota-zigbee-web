// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package tasmota is the only package that knows the MQTT topics, commands
// and message formats of a Tasmota Zigbee bridge.
package tasmota

import (
	"fmt"
	"strings"
)

// Defaults of Tasmota (FullTopic, Prefix1 to Prefix3).
const (
	DefaultFullTopic = "%prefix%/%topic%/"
	DefaultPrefixes  = "cmnd,stat,tele"
)

// Kind is the prefix of a topic: who sends what.
type Kind int

const (
	Unknown Kind = iota
	Stat         // answers to commands
	Tele         // telemetry, Zigbee messages and the last will
)

// Topics builds and recognises the topics of one bridge.
type Topics struct {
	topic            string
	cmnd, stat, tele string // with trailing slash
}

// NewTopics checks the Tasmota settings Topic, FullTopic and the three
// prefixes (comma-separated).
func NewTopics(topic, fullTopic, prefixes string) (Topics, error) {
	// The topic is also the name of a directory and part of the web addresses.
	if topic == "" || topic == "." || topic == ".." || strings.ContainsAny(topic, "+#/ \x00") {
		return Topics{}, fmt.Errorf("TASMOTA_TOPIC must be the topic of a device without / + # and spaces, or several separated by commas, got %q", topic)
	}
	if !strings.Contains(fullTopic, "%prefix%") || !strings.Contains(fullTopic, "%topic%") ||
		strings.ContainsAny(fullTopic, "+# \x00") {
		return Topics{}, fmt.Errorf("TASMOTA_FULL_TOPIC must contain %%prefix%% and %%topic%%, got %q", fullTopic)
	}
	parts := strings.Split(prefixes, ",")
	if len(parts) != 3 {
		return Topics{}, fmt.Errorf("TASMOTA_PREFIXES must be three names like %s, got %q", DefaultPrefixes, prefixes)
	}
	seen := map[string]bool{}
	for i, prefix := range parts {
		parts[i] = strings.TrimSpace(prefix)
		if parts[i] == "" || seen[parts[i]] || strings.ContainsAny(parts[i], "+# \x00") {
			return Topics{}, fmt.Errorf("TASMOTA_PREFIXES must be three different names like %s, got %q", DefaultPrefixes, prefixes)
		}
		seen[parts[i]] = true
	}
	build := func(prefix string) string {
		full := strings.NewReplacer("%prefix%", prefix, "%topic%", topic).Replace(fullTopic)
		return strings.TrimRight(full, "/") + "/"
	}
	return Topics{topic: topic, cmnd: build(parts[0]), stat: build(parts[1]), tele: build(parts[2])}, nil
}

// Name is the Tasmota topic, the name of the bridge.
func (t Topics) Name() string { return t.topic }

// Command is the topic that runs a command.
func (t Topics) Command(name string) string { return t.cmnd + name }

// Subscriptions are the topic filters of the bridge.
func (t Topics) Subscriptions() []string { return []string{t.stat + "#", t.tele + "#"} }

// Split returns the kind of a received topic and the rest after its prefix.
func (t Topics) Split(topic string) (Kind, string) {
	if rest, ok := strings.CutPrefix(topic, t.stat); ok {
		return Stat, rest
	}
	if rest, ok := strings.CutPrefix(topic, t.tele); ok {
		return Tele, rest
	}
	return Unknown, ""
}
