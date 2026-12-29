// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package live tells the event streams of the browsers what has changed.
//
// It carries no content: a stream takes the collected changes and renders the
// current state. Changes add up while a browser is slow, so nothing is queued
// without limit and an old value never overtakes a newer one.
package live

import (
	"errors"
	"slices"
	"sync"

	"github.com/noschvie/tasmota-zigbee-web/internal/state"
)

// MaxSubscriptions limits the open event streams.
const MaxSubscriptions = 100

var (
	// ErrTooMany is returned when MaxSubscriptions are active.
	ErrTooMany = errors.New("too many live views open")
	// ErrClosed is returned after Close.
	ErrClosed = errors.New("live view is shutting down")
)

// Subscription collects the changes for one browser.
type Subscription struct {
	// Wake receives a value when there are changes to take; it is closed
	// when the hub closes.
	Wake <-chan struct{}

	hub     *Hub
	wake    chan struct{}
	pending state.Change
}

// Hub distributes changes to all subscriptions.
type Hub struct {
	mu     sync.Mutex
	subs   map[*Subscription]struct{}
	closed bool
}

// NewHub returns a hub without subscriptions.
func NewHub() *Hub { return &Hub{subs: map[*Subscription]struct{}{}} }

// Publish adds a change to all subscriptions; it never blocks.
func (h *Hub) Publish(change state.Change) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for sub := range h.subs {
		sub.pending.Bridge = sub.pending.Bridge || change.Bridge
		sub.pending.Pairing = sub.pending.Pairing || change.Pairing
		sub.pending.Groups = sub.pending.Groups || change.Groups
		sub.pending.Map = sub.pending.Map || change.Map
		for _, id := range change.Devices {
			if !slices.Contains(sub.pending.Devices, id) {
				sub.pending.Devices = append(sub.pending.Devices, id)
			}
		}
		sub.pending.Removed = append(sub.pending.Removed, change.Removed...)
		select {
		case sub.wake <- struct{}{}:
		default: // already signalled
		}
	}
}

// Subscribe registers a browser.
func (h *Hub) Subscribe() (*Subscription, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, ErrClosed
	}
	if len(h.subs) >= MaxSubscriptions {
		return nil, ErrTooMany
	}
	wake := make(chan struct{}, 1)
	sub := &Subscription{Wake: wake, wake: wake, hub: h}
	h.subs[sub] = struct{}{}
	return sub, nil
}

// Take returns the collected changes and starts over.
func (s *Subscription) Take() state.Change {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	change := s.pending
	s.pending = state.Change{}
	return change
}

// Unsubscribe removes the browser; calling it twice is harmless.
func (s *Subscription) Unsubscribe() {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	delete(s.hub.subs, s)
}

// Close ends all subscriptions, so that open streams do not delay the shutdown.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for sub := range h.subs {
		delete(h.subs, sub)
		close(sub.wake)
	}
}
