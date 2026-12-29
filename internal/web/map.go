// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// The page "Map" shows who hears whom in the Zigbee network. The drawing is
// made on the server: a tree from the left (the bridge) to the right, with the
// other connections as thin lines.

// MapView is the page of the network map.
type MapView struct {
	Region
	Locked, Running bool
	Progress, Error string
	// ReadAt is empty until the network has been read.
	ReadAt  string
	Drawing Drawing
	Rows    []MapRow
}

// Drawing is the map with all positions in pixels.
type Drawing struct {
	Width, Height int
	Nodes         []MapNode
	Links         []MapLink
}

// ViewBox is the attribute of the svg element.
func (d Drawing) ViewBox() string { return fmt.Sprintf("0 0 %d %d", d.Width, d.Height) }

// MapNode is a device on the map.
type MapNode struct {
	Label, Kind string
	Path        string // of its page; empty for the bridge and unknown devices
	Class       string
	X, Y        int
}

// Title is the full text, because long names are cut off in the box.
func (n MapNode) Title() string { return n.Label + ", " + n.Kind }

// MapLink is a line between two devices.
type MapLink struct {
	Line, Class, Title string
	// Text is the signal at X, Y; only the lines of the tree have one.
	Text string
	X, Y int
}

// MapRow is a device in the table below the map.
type MapRow struct {
	Label, Kind, Path, Problem string
	Neighbors                  []MapNeighbor
}

// Span is the number of table rows of the device.
func (r MapRow) Span() string { return strconv.Itoa(max(1, len(r.Neighbors))) }

// MapNeighbor is a neighbor of a device with the signal in both directions.
type MapNeighbor struct {
	Label, To, From string
	Class           string
}

// Sizes in the drawing. A box is high enough to be touched.
const (
	nodeWidth, nodeHeight = 176, 44
	columnGap, rowGap     = 88, 14
	drawingMargin         = 4
)

// Limits of the signal. Zigbee does not define what a value means in practice.
const goodSignal, fairSignal = 100, 50

func signalClass(quality int) string {
	switch {
	case quality == 0:
		return "unknown"
	case quality >= goodSignal:
		return "good"
	case quality >= fairSignal:
		return "fair"
	}
	return "weak"
}

func signalText(quality int) string {
	if quality == 0 {
		return "–"
	}
	return strconv.Itoa(quality)
}

// meshNode is a device in the graph.
type meshNode struct {
	id, label, path string
	kind            tasmota.DeviceType
	problem         string
	links           []*meshLink
	// parent is the way to the bridge in the tree; nil without one. depth is the
	// number of steps, cost what they cost together.
	parent      *meshLink
	children    []*meshNode
	depth, cost int
	reached     bool
	x, y        int
}

// meshLink connects two devices. The first signal is how well a hears b.
type meshLink struct {
	a, b               *meshNode
	aHearsB, bHearsA   int
	parentOfB, inverse bool // a is the parent of b, or b that of a
}

func (l *meshLink) other(n *meshNode) *meshNode {
	if l.a == n {
		return l.b
	}
	return l.a
}

// heard returns how well the neighbor hears n, and how well n hears it.
func (l *meshLink) heard(n *meshNode) (to, from int) {
	if l.a == n {
		return l.bHearsA, l.aHearsB
	}
	return l.aHearsB, l.bHearsA
}

// quality is the signal of the weaker direction, as far as known.
func (l *meshLink) quality() int {
	if l.aHearsB == 0 || l.bHearsA == 0 {
		return max(l.aHearsB, l.bHearsA)
	}
	return min(l.aHearsB, l.bHearsA)
}

// cost prefers two good connections to one that is not.
func (l *meshLink) cost() int {
	return map[string]int{"good": 1, "fair": 3, "unknown": 4, "weak": 6}[signalClass(l.quality())]
}

// buildMesh returns the devices with all connections. The bridge is the first.
func buildMesh(tables []state.NeighborTable, devices []state.Device, bridge string) []*meshNode {
	root := &meshNode{id: tasmota.Coordinator, label: bridge, kind: tasmota.TypeCoordinator}
	nodes := []*meshNode{root}
	byID := map[string]*meshNode{root.id: root}
	add := func(node *meshNode) {
		nodes = append(nodes, node)
		byID[node.id] = node
	}
	for _, d := range devices {
		node := &meshNode{id: d.ID, label: cmp.Or(d.Name, d.ShortAddress)}
		if d.Complete() {
			node.path = DeviceView{ID: d.ID}.Path()
		}
		add(node)
	}
	links := map[[2]*meshNode]*meshLink{}
	for _, table := range tables {
		owner := byID[table.ID]
		if owner == nil {
			continue // removed since
		}
		owner.problem = table.Problem
		if owner != root && table.Problem == "" {
			owner.kind = tasmota.TypeRouter // others have no table
		}
		for _, entry := range table.Neighbors {
			neighbor := byID[entry.ID]
			if neighbor == nil {
				if tasmota.ValidIEEE(entry.ID) {
					continue // removed since
				}
				neighbor = &meshNode{id: entry.ID, label: entry.ID}
				add(neighbor)
			}
			if neighbor.kind == "" || neighbor.kind == tasmota.TypeEndDevice && entry.Type == tasmota.TypeRouter {
				neighbor.kind = entry.Type
			}
			link := links[[2]*meshNode{neighbor, owner}]
			if link != nil { // seen from the other side
				link.bHearsA = entry.Quality
				link.parentOfB = link.parentOfB || entry.Relation == tasmota.RelationParent
				link.inverse = link.inverse || entry.Relation == tasmota.RelationChild
				continue
			}
			link = &meshLink{a: owner, b: neighbor, aHearsB: entry.Quality,
				parentOfB: entry.Relation == tasmota.RelationChild, inverse: entry.Relation == tasmota.RelationParent}
			links[[2]*meshNode{owner, neighbor}] = link
			owner.links, neighbor.links = append(owner.links, link), append(neighbor.links, link)
		}
	}
	return nodes
}

// growTree finds the best connection of every device to the bridge (Dijkstra).
// An end device only talks to its parent, and never forwards messages.
func growTree(nodes []*meshNode) {
	root := nodes[0]
	root.reached = true
	done := map[*meshNode]bool{}
	for {
		var node *meshNode
		for _, n := range nodes {
			if n.reached && !done[n] && (node == nil || n.cost < node.cost) {
				node = n
			}
		}
		if node == nil {
			break
		}
		done[node] = true
		if node.parent != nil {
			parent := node.parent.other(node)
			node.depth = parent.depth + 1
			parent.children = append(parent.children, node)
		}
		if node.kind == tasmota.TypeEndDevice {
			continue
		}
		for _, link := range node.links {
			next := link.other(node)
			if done[next] || next.kind == tasmota.TypeEndDevice && next.hasParent() && !link.isParent(node) {
				continue
			}
			if cost := node.cost + link.cost(); !next.reached || cost < next.cost ||
				cost == next.cost && link.quality() > next.parent.quality() {
				next.reached, next.cost, next.parent = true, cost, link
			}
		}
	}
	for _, node := range nodes {
		slices.SortFunc(node.children, byLabel)
	}
}

func byLabel(a, b *meshNode) int {
	return cmp.Or(cmp.Compare(strings.ToLower(a.label), strings.ToLower(b.label)), cmp.Compare(a.id, b.id))
}

// isParent reports whether n was named as the parent of the other device.
func (l *meshLink) isParent(n *meshNode) bool {
	return l.a == n && l.parentOfB || l.b == n && l.inverse
}

func (n *meshNode) hasParent() bool {
	return slices.ContainsFunc(n.links, func(l *meshLink) bool { return l.isParent(l.other(n)) })
}

// arrange sets the positions and returns the devices from top to bottom in
// the order of the tree; those without a connection to the bridge are last.
func arrange(nodes []*meshNode) (ordered []*meshNode, height int) {
	y := drawingMargin
	column := func(depth int) int { return drawingMargin + depth*(nodeWidth+columnGap) }
	var place func(*meshNode)
	place = func(n *meshNode) {
		ordered = append(ordered, n)
		n.x = column(n.depth)
		if len(n.children) == 0 {
			n.y = y
			y += nodeHeight + rowGap
			return
		}
		for _, child := range n.children {
			place(child)
		}
		n.y = (n.children[0].y + n.children[len(n.children)-1].y) / 2
	}
	place(nodes[0])
	lost := slices.DeleteFunc(slices.Clone(nodes), func(n *meshNode) bool { return n.reached })
	slices.SortFunc(lost, byLabel)
	for _, n := range lost {
		n.depth = 1
		place(n)
	}
	return ordered, y - rowGap + drawingMargin
}

func (n *meshNode) kindText() string {
	switch {
	case n.kind == tasmota.TypeCoordinator:
		return "Bridge"
	case !n.reached && len(n.links) == 0:
		return "Not found"
	case n.path == "" && strings.HasPrefix(n.label, "0x"):
		return "Unknown device"
	case n.kind == tasmota.TypeRouter:
		return "Router"
	case n.kind == tasmota.TypeEndDevice:
		return "End device"
	}
	return "Unknown type"
}

func draw(nodes []*meshNode, height int) Drawing {
	drawing := Drawing{Height: height}
	right := 0
	drawn := map[*meshLink]bool{}
	var tree, others []MapLink
	for _, n := range nodes {
		right = max(right, n.x+nodeWidth)
		class := "map-node"
		switch {
		case n.kind == tasmota.TypeCoordinator:
			class += " bridge"
		case !n.reached:
			class += " lost"
		}
		drawing.Nodes = append(drawing.Nodes, MapNode{Label: n.label, Kind: n.kindText(), Path: n.path, Class: class, X: n.x, Y: n.y})
		for _, link := range n.links {
			if drawn[link] {
				continue
			}
			drawn[link] = true
			from, to := link.a, link.b
			if from.x > to.x || from.x == to.x && from.y > to.y {
				from, to = to, from
			}
			line := MapLink{Class: "map-link " + signalClass(link.quality()), Title: linkTitle(from, link)}
			x1, y1, x2, y2 := from.x+nodeWidth, from.y+nodeHeight/2, to.x, to.y+nodeHeight/2
			if from.x == to.x { // an arc on the right side of the column
				bend := min(columnGap-12, 24+(y2-y1)/6)
				line.Line = fmt.Sprintf("M%d %dC%d %d %d %d %d %d", x1, y1, x1+bend, y1, x1+bend, y2, x1, y2)
				right = max(right, x1+bend)
			} else {
				middle := (x1 + x2) / 2
				line.Line = fmt.Sprintf("M%d %dC%d %d %d %d %d %d", x1, y1, middle, y1, middle, y2, x2, y2)
			}
			if from.parent == link || to.parent == link {
				line.Class += " main"
				line.Text, line.X, line.Y = signalText(link.quality()), x2-6, y2-6
				if y1 < y2 { // the line comes from above
					line.Y = y2 + 15
				}
				tree = append(tree, line)
			} else {
				others = append(others, line)
			}
		}
	}
	drawing.Links = append(others, tree...) // the tree is on top
	drawing.Width = right + drawingMargin
	return drawing
}

func linkTitle(n *meshNode, link *meshLink) string {
	to, from := link.heard(n)
	other := link.other(n)
	return fmt.Sprintf("%s to %s: %s, back: %s", n.label, other.label, signalText(to), signalText(from))
}

func mapRows(nodes []*meshNode) []MapRow {
	var rows []MapRow
	for _, n := range nodes {
		row := MapRow{Label: n.label, Kind: n.kindText(), Path: n.path, Problem: n.problem}
		links := slices.Clone(n.links)
		slices.SortStableFunc(links, func(a, b *meshLink) int {
			if first := n.parent; first != nil && (a == first) != (b == first) {
				if a == first {
					return -1
				}
				return 1
			}
			return cmp.Or(cmp.Compare(b.quality(), a.quality()), byLabel(a.other(n), b.other(n)))
		})
		for _, link := range links {
			to, from := link.heard(n)
			row.Neighbors = append(row.Neighbors, MapNeighbor{Label: link.other(n).label, To: signalText(to), From: signalText(from),
				Class: signalClass(link.quality())})
		}
		rows = append(rows, row)
	}
	return rows
}

// labelLimit is how much of a name fits into a box; the svg cuts off the rest
// of a name with wide letters.
const labelLimit = 25

// Short is the name in the box.
func (n MapNode) Short() string {
	if runes := []rune(n.Label); len(runes) > labelLimit {
		return strings.TrimSpace(string(runes[:labelLimit-1])) + "…"
	}
	return n.Label
}

func (h *handler) mapView(problem string) MapView {
	snapshot, network := h.State.Snapshot(), h.State.NetworkMap()
	view := MapView{Region: h.region(snapshot), Running: network.Command.Phase == state.Running, Error: network.Command.Error}
	view.Locked = view.Running || !snapshot.Bridge.Controllable()
	if view.Running {
		view.Progress = fmt.Sprintf("Asking device %d of at least %d…", min(network.Asked+1, network.Known), network.Known)
	} else if problem != "" {
		view.Error = problem
	}
	if network.ReadAt.IsZero() {
		return view
	}
	view.ReadAt = network.ReadAt.In(h.Location).Format("2006-01-02 15:04:05")
	nodes := buildMesh(network.Tables, snapshot.Devices, view.Bridge.Name)
	growTree(nodes)
	ordered, height := arrange(nodes)
	view.Drawing, view.Rows = draw(ordered, height), mapRows(ordered)
	return view
}

// mapChanged returns a function that says whether the page looks different
// than at the last call. Most reports of devices do not change it.
func (h *handler) mapChanged() func() bool {
	look := func() MapView {
		view := h.mapView("")
		view.Revision = ""
		return view
	}
	shown := look()
	return func() bool {
		current := look()
		changed := !reflect.DeepEqual(current, shown)
		shown = current
		return changed
	}
}

func (h *handler) networkMap(w http.ResponseWriter, r *http.Request) {
	h.render(w, r, http.StatusOK, MapPage(h.meta("Map", pageMap, url.Values{"page": {pageMap}}), h.mapView("")))
}

func (h *handler) readMap(w http.ResponseWriter, r *http.Request) {
	status, problem := h.act(w, r, h.Commands.ReadMap)
	h.render(w, r, status, mapLive(h.mapView(problem)))
}
