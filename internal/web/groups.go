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

// GroupLink leads to the page of a group.
type GroupLink struct{ Number, Label, Path string }

func groupLink(g state.Group) GroupLink {
	number := strconv.Itoa(g.ID)
	return GroupLink{Number: number, Label: cmp.Or(g.Name, "Group "+number), Path: "/groups/" + number}
}

// GroupView is a group in the list and on its own page.
type GroupView struct {
	GroupLink
	Name       string
	Members    []MemberView
	Scenes     []SceneView
	Switchable bool
	Power      *bool // nil if unknown or not the same everywhere
	PowerText  string
	Brightness *SliderView // nil if no device has one
	ColorTemp  *SliderView
	CommandView
}

// MemberView is a device of a group.
type MemberView struct {
	ID, Label, Model             string
	Known                        bool // false: the bridge does not know it
	StatusIndicator, StatusLabel string
	State                        string
}

// SceneView is a scene of a group.
type SceneView struct {
	Number, Label, Name string
	// Stored says which devices have the scene.
	Stored   string
	Complete bool
}

// ActionPath is the path of an action of the group.
func (g GroupView) ActionPath(action ...string) string {
	return g.Path + "/" + strings.Join(action, "/")
}

// MemberNames are the names of all devices in one line.
func (g GroupView) MemberNames() string {
	var names []string
	for _, member := range g.Members {
		names = append(names, member.Label)
	}
	return strings.Join(names, ", ")
}

func (h *handler) groupView(g state.Group, snapshot state.Snapshot) GroupView {
	view := GroupView{GroupLink: groupLink(g), Name: g.Name, CommandView: commandView(g.Command, snapshot.Bridge)}
	view.Locked = view.Locked || snapshot.GroupsRead.Phase == state.Running
	var devices []state.Device
	for _, device := range snapshot.Devices { // sorted by name
		if g.Has(device.ID) {
			devices = append(devices, device)
			view.Members = append(view.Members, h.memberView(device, snapshot.Bridge))
		}
	}
	names := map[string]string{}
	for _, member := range view.Members {
		names[member.ID] = member.Label
	}
	for _, id := range g.Members {
		if names[id] == "" {
			names[id] = id
			view.Members = append(view.Members, MemberView{ID: id, Label: id, StatusIndicator: "muted", StatusLabel: "Not known to the bridge", State: "–"})
		}
	}
	for _, scene := range g.Scenes {
		view.Scenes = append(view.Scenes, sceneView(scene, view.Members))
	}

	// The last values of a device without power say nothing about the group.
	if reachable := slices.DeleteFunc(slices.Clone(devices), func(d state.Device) bool {
		return d.Reachable != nil && !*d.Reachable
	}); len(reachable) > 0 {
		devices = reachable
	}
	view.Switchable = slices.ContainsFunc(devices, state.Device.Switchable)
	view.Power, view.PowerText = groupPower(devices)
	view.Brightness, view.ColorTemp = groupSliders(devices)
	return view
}

func (h *handler) memberView(d state.Device, b state.Bridge) MemberView {
	device := h.deviceView(d, b)
	var values []string
	if d.Power != nil {
		values = append(values, map[bool]string{true: "On", false: "Off"}[*d.Power])
	}
	for _, slider := range []func(state.Device) *SliderView{
		func(d state.Device) *SliderView { s, _ := sliders(d); return s },
		func(d state.Device) *SliderView { _, s := sliders(d); return s },
	} {
		if s := slider(d); s != nil && s.Known {
			values = append(values, s.Text())
		}
	}
	return MemberView{ID: d.ID, Label: device.Label, Model: device.Model, Known: true, StatusIndicator: device.StatusIndicator,
		StatusLabel: device.StatusLabel, State: cmp.Or(strings.Join(values, " · "), "Not reported yet")}
}

func sceneView(scene state.Scene, members []MemberView) SceneView {
	number := strconv.Itoa(scene.ID)
	view := SceneView{Number: number, Label: cmp.Or(scene.Name, "Scene "+number), Name: scene.Name, Stored: "All devices", Complete: true}
	var missing []string
	for _, member := range members {
		if !slices.Contains(scene.Members, member.ID) {
			missing = append(missing, member.Label)
		}
	}
	if len(missing) > 0 {
		view.Complete, view.Stored = false, fmt.Sprintf("%d of %d devices, not in %s", len(members)-len(missing), len(members), strings.Join(missing, ", "))
	}
	return view
}

// groupPower combines the states of the devices. text explains why neither
// Off nor On applies.
func groupPower(devices []state.Device) (power *bool, text string) {
	on, known := 0, 0
	for _, device := range devices {
		if device.Power != nil {
			known++
			if *device.Power {
				on++
			}
		}
	}
	switch {
	case known == 0:
		return nil, "Not reported yet"
	case on > 0 && on < known:
		return nil, fmt.Sprintf("%d of %d are on", on, known)
	}
	all := on > 0
	return &all, ""
}

// groupSliders combine the values of the devices. If they differ, the slider
// is in the middle and its text has the range.
func groupSliders(devices []state.Device) (brightness, colorTemp *SliderView) {
	var levels, temperatures []SliderView
	for _, device := range devices {
		level, ct := sliders(device)
		if level != nil {
			levels = append(levels, *level)
		}
		if ct != nil {
			temperatures = append(temperatures, *ct)
		}
	}
	brightness = combine(levels, 1, func(low, high int) string { return fmt.Sprintf("%d to %d %%", low, high) })
	colorTemp = combine(temperatures, 5, func(low, high int) string { return fmt.Sprintf("%d to %d K", kelvin(high), kelvin(low)) })
	return brightness, colorTemp
}

// combine returns nil without sliders. Values within tolerance are the same:
// devices round them.
func combine(sliders []SliderView, tolerance int, mixed func(low, high int) string) *SliderView {
	if len(sliders) == 0 {
		return nil
	}
	combined := sliders[0]
	var values []int
	for _, slider := range sliders {
		combined.Min, combined.Max = min(combined.Min, slider.Min), max(combined.Max, slider.Max)
		if slider.Known {
			values = append(values, slider.Value)
		}
	}
	if len(values) == 0 {
		return &combined
	}
	low, high := slices.Min(values), slices.Max(values)
	combined.Known, combined.Value = true, values[0]
	if high-low > tolerance {
		combined.Value, combined.Mixed = (low+high)/2, mixed(low, high)
	}
	return &combined
}

// GroupsView is the list of the groups.
type GroupsView struct {
	Region
	Groups []GroupView
	Read   CommandView // the command that reads the groups from the devices
}

func (h *handler) groupsView(problem string) GroupsView {
	snapshot := h.State.Snapshot()
	view := GroupsView{Region: h.region(snapshot), Read: commandView(snapshot.GroupsRead, snapshot.Bridge)}
	for _, group := range snapshot.Groups {
		view.Groups = append(view.Groups, h.groupView(group, snapshot))
		view.Read.Locked = view.Read.Locked || group.Command.Phase == state.Running
	}
	view.Read.setProblem(state.ReadGroups, problem)
	return view
}

// GroupDetailView is the page of one group.
type GroupDetailView struct {
	Region
	Known bool
	Group GroupView
}

func (h *handler) groupDetail(id int) GroupDetailView {
	snapshot := h.State.Snapshot()
	view := GroupDetailView{Region: h.region(snapshot), Group: GroupView{GroupLink: groupLink(state.Group{ID: id})}}
	for _, group := range snapshot.Groups {
		if group.ID == id {
			view.Known, view.Group = true, h.groupView(group, snapshot)
		}
	}
	return view
}

// groupRoutes adds the pages and actions of the groups.
func (h *handler) groupRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /groups", h.groups)
	mux.HandleFunc("GET /groups/new", h.newGroup)
	mux.HandleFunc("GET /groups/{group}", h.group)
	mux.HandleFunc("GET /groups/{group}/members", h.memberChoice)
	mux.HandleFunc("POST /groups", h.createGroup)
	mux.HandleFunc("POST /groups/read", func(w http.ResponseWriter, r *http.Request) {
		status, problem := h.act(w, r, h.Commands.ReadGroups)
		h.render(w, r, status, groupsLive(h.groupsView(problem)))
	})

	// action adds an action. A problem is shown in the dialog with the name,
	// or without one next to the control of this kind.
	action := func(path, dialog string, kind state.CommandKind, run func(id int, form url.Values) error) {
		mux.HandleFunc("POST /groups/{group}/"+path, func(w http.ResponseWriter, r *http.Request) {
			id, _ := strconv.Atoi(r.PathValue("group")) // 0 is unknown
			status, problem := h.act(w, r, func() error { return run(id, r.PostForm) })
			if problem != "" && dialog != "" {
				h.answerDialog(w, r, status, dialog, problem)
				return
			}
			if r.URL.Query().Has("list") {
				view := h.groupsView("")
				for i := range view.Groups {
					if view.Groups[i].Number == strconv.Itoa(id) {
						view.Groups[i].setProblem(kind, problem)
					}
				}
				h.render(w, r, status, groupsLive(view))
				return
			}
			view := h.groupDetail(id)
			view.Group.setProblem(kind, problem)
			h.render(w, r, status, groupLive(view))
		})
	}
	value := func(run func(id, value int) error) func(int, url.Values) error {
		return func(id int, form url.Values) error {
			value, err := strconv.Atoi(form.Get("value"))
			if err != nil {
				return commands.ErrInvalid
			}
			return run(id, value)
		}
	}
	scene := func(run func(id, scene int, form url.Values) error) func(int, url.Values) error {
		return func(id int, form url.Values) error {
			scene, err := strconv.Atoi(form.Get("scene"))
			if err != nil || !tasmota.ValidScene(scene) {
				return fmt.Errorf("%w: unknown scene", commands.ErrInvalid)
			}
			return run(id, scene, form)
		}
	}
	name := func(form url.Values) string { return strings.TrimSpace(form.Get("name")) }

	action("power", "", state.Power, func(id int, form url.Values) error {
		power, ok := tasmota.ParsePower(form.Get("power"))
		if !ok {
			return commands.ErrInvalid
		}
		return h.Commands.GroupPower(id, power)
	})
	action("dimmer", "", state.Dimmer, value(h.Commands.GroupDimmer))
	action("color-temperature", "", state.CT, value(h.Commands.GroupColorTemperature))
	action("name", "group-name", state.Name, func(id int, form url.Values) error { return h.Commands.RenameGroup(id, name(form)) })
	action("remove", "remove-group", state.RemoveGroup, func(id int, _ url.Values) error { return h.Commands.RemoveGroup(id) })
	action("members", "add-members", state.AddMembers, func(id int, form url.Values) error {
		return h.Commands.AddMembers(id, form["device"])
	})
	action("members/remove", "remove-member", state.RemoveMember, func(id int, form url.Values) error {
		return h.Commands.RemoveMember(id, form.Get("device"))
	})
	action("scenes", "store-scene", state.StoreScene, func(id int, form url.Values) error { return h.Commands.StoreScene(id, 0, name(form)) })
	action("scenes/store", "update-scene", state.StoreScene, scene(func(id, scene int, _ url.Values) error { return h.Commands.StoreScene(id, scene, "") }))
	action("scenes/recall", "", state.RecallScene, scene(func(id, scene int, _ url.Values) error { return h.Commands.RecallScene(id, scene) }))
	action("scenes/name", "scene-name", state.Name, scene(func(id, scene int, form url.Values) error { return h.Commands.RenameScene(id, scene, name(form)) }))
	action("scenes/remove", "remove-scene", state.RemoveScene, scene(func(id, scene int, _ url.Values) error { return h.Commands.RemoveScene(id, scene) }))
}

func (h *handler) groups(w http.ResponseWriter, r *http.Request) {
	h.render(w, r, http.StatusOK, GroupsPage(h.meta("Groups", pageGroups, url.Values{"page": {pageGroups}}), h.groupsView("")))
}

func (h *handler) group(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("group"))
	if err != nil || !tasmota.ValidGroup(id) {
		http.NotFound(w, r)
		return
	}
	view := h.groupDetail(id)
	status := http.StatusOK
	if !view.Known {
		status = http.StatusNotFound
	}
	h.render(w, r, status, GroupPage(h.meta(view.Group.Label, pageGroups, url.Values{"page": {pageGroup}, "group": {view.Group.Number}}), view))
}

// firstGroup is the first suggested number. Low numbers are more often used
// by devices that come with a group of their own.
const firstGroup = 100

// newGroup answers with the fields for a new group and a number that is free,
// as far as known.
func (h *handler) newGroup(w http.ResponseWriter, r *http.Request) {
	id := firstGroup
	for groups := h.State.Groups(); ; id++ {
		if _, used := groups[id]; !used {
			break
		}
	}
	h.render(w, r, http.StatusOK, newGroupFields(strconv.Itoa(id)))
}

// createGroup adds a group and opens its page.
func (h *handler) createGroup(w http.ResponseWriter, r *http.Request) {
	id := 0
	status, problem := h.act(w, r, func() error {
		id, _ = strconv.Atoi(strings.TrimSpace(r.PostForm.Get("number"))) // 0 is refused
		return h.Commands.CreateGroup(id, strings.TrimSpace(r.PostForm.Get("name")))
	})
	if problem != "" {
		h.answerDialog(w, r, status, "create-group", problem)
		return
	}
	w.Header().Set("HX-Redirect", string(appURL(r.Context(), fmt.Sprintf("/groups/%d", id))))
	w.WriteHeader(http.StatusCreated)
}

// memberChoice answers with the devices that can be added to a group.
func (h *handler) memberChoice(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.PathValue("group"))
	group, ok := h.State.Group(id)
	if !ok {
		h.render(w, r, http.StatusNotFound, dialogProblem("This group does not exist any more."))
		return
	}
	snapshot := h.State.Snapshot()
	var choice []MemberView
	for _, device := range snapshot.Devices {
		if device.CanJoinGroups() && !group.Has(device.ID) {
			choice = append(choice, h.memberView(device, snapshot.Bridge))
		}
	}
	h.render(w, r, http.StatusOK, memberFields(choice))
}
