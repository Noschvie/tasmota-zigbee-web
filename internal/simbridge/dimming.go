// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package simbridge

import (
	"encoding/hex"
	"strings"
	"time"
)

// movement is a brightness that changes until it is stopped.
type movement struct {
	start    time.Time
	from, to int
	rate     float64 // levels per second
}

// settle sets the brightness that a movement has reached by now.
func (d *Device) settle() {
	if d.moving == nil {
		return
	}
	way := int(time.Since(d.moving.start).Seconds() * d.moving.rate)
	level := min(d.moving.from+way, d.moving.to)
	if d.moving.to < d.moving.from {
		level = max(d.moving.from-way, d.moving.to)
	}
	d.Dimmer = &level
	if level == d.moving.to {
		d.moving = nil
	}
}

// move carries out Move (01, 05), Step (02, 06) and Stop of the cluster 0x0008.
// 05 and 06 also switch on. Every other command ends a movement.
func (d *Device) move(raw string, named map[string]any) {
	if raw == "" && named == nil || d.Dimmer == nil {
		return // only read
	}
	d.settle()
	d.moving = nil
	command, parameters, _ := strings.Cut(raw, "/")
	bytes, _ := hex.DecodeString(parameters)
	command, ok := strings.CutPrefix(command, "0008!")
	withPower := command == "05" || command == "06"
	if !ok || len(bytes) < 2 || !withPower && d.Power != nil && *d.Power == 0 {
		return // a lamp that is off ignores the commands without power
	}
	const lowest, highest = 1, 254
	m := movement{start: time.Now(), from: *d.Dimmer, to: highest, rate: float64(bytes[1])}
	if withPower && d.Power != nil && *d.Power == 0 {
		on := 1
		d.Power, m.from = &on, lowest
	}
	if bytes[0] == 1 {
		m.to = lowest
	}
	if (command == "02" || command == "06") && len(bytes) == 4 {
		size := int(bytes[1])
		m.rate = float64(size) * 10 / float64(int(bytes[2])|int(bytes[3])<<8)
		if bytes[0] == 1 {
			m.to = max(m.from-size, lowest)
		} else {
			m.to = min(m.from+size, highest)
		}
	}
	level := m.from
	d.Dimmer, d.moving = &level, &m
}
