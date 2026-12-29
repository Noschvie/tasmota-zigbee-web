// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package state

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

// maxGroups limits the groups, which can come from outside.
const maxGroups = 200

// Group is a Zigbee group. The devices themselves know which groups they
// belong to and which scenes they have stored; this is what they reported
// last. Only the names are not known to any device.
type Group struct {
	ID      int // the number that is used in the Zigbee network
	Name    string
	Members []string // sorted ids of devices, also of those the bridge does not know now
	Scenes  []Scene  // sorted by ID
	Command CommandStatus
}

// Scene is a state of the devices of a group that they remember.
type Scene struct {
	ID   int    `json:"id"`
	Name string `json:"name,omitempty"`
	// Members are the devices that have stored it.
	Members []string `json:"members,omitempty"`
}

// StoredGroup is a group as it is kept in a file.
type StoredGroup struct {
	Name    string   `json:"name,omitempty"`
	Members []string `json:"members,omitempty"`
	Scenes  []Scene  `json:"scenes,omitempty"`
}

// GroupTable holds the groups by their numbers.
type GroupTable map[int]StoredGroup

// load returns the groups of a table without invalid entries.
func (t GroupTable) load() map[int]*Group {
	groups := map[int]*Group{}
	for id, stored := range t {
		if !tasmota.ValidGroup(id) {
			continue
		}
		group := &Group{ID: id, Name: stored.Name, Members: sorted(stored.Members)}
		for _, scene := range stored.Scenes {
			if tasmota.ValidScene(scene.ID) && group.scene(scene.ID) == nil {
				*group.addScene(scene.ID) = Scene{ID: scene.ID, Name: scene.Name, Members: sorted(scene.Members)}
			}
		}
		groups[id] = group
	}
	return groups
}

func sorted(ids []string) []string {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	return slices.Compact(ids)
}

// Has reports whether a device belongs to the group.
func (g Group) Has(id string) bool { return slices.Contains(g.Members, id) }

// clone returns a copy that shares nothing with the group.
func (g Group) clone() Group {
	g.Members, g.Scenes = slices.Clone(g.Members), slices.Clone(g.Scenes)
	for i := range g.Scenes {
		g.Scenes[i].Members = slices.Clone(g.Scenes[i].Members)
	}
	return g
}

func (g *Group) scene(id int) *Scene {
	for i := range g.Scenes {
		if g.Scenes[i].ID == id {
			return &g.Scenes[i]
		}
	}
	return nil
}

func (g *Group) addScene(id int) *Scene {
	if scene := g.scene(id); scene != nil {
		return scene
	}
	i, _ := slices.BinarySearchFunc(g.Scenes, id, func(s Scene, id int) int { return cmp.Compare(s.ID, id) })
	g.Scenes = slices.Insert(g.Scenes, i, Scene{ID: id})
	return &g.Scenes[i]
}

// leave removes a device and its scenes, as the device itself does.
func (g *Group) leave(id string) bool {
	changed := remove(&g.Members, id)
	for i := range g.Scenes {
		changed = g.forgetScene(&g.Scenes[i], id) || changed
	}
	g.dropEmptyScenes()
	return changed
}

func (g *Group) forgetScene(scene *Scene, id string) bool { return remove(&scene.Members, id) }

// dropEmptyScenes removes the scenes that no device has.
func (g *Group) dropEmptyScenes() {
	g.Scenes = slices.DeleteFunc(g.Scenes, func(s Scene) bool { return len(s.Members) == 0 })
}

func insert(ids *[]string, id string) bool {
	i, found := slices.BinarySearch(*ids, id)
	if !found {
		*ids = slices.Insert(*ids, i, id)
	}
	return !found
}

func remove(ids *[]string, id string) bool {
	i, found := slices.BinarySearch(*ids, id)
	if found {
		*ids = slices.Delete(*ids, i, i+1)
	}
	return found
}

func (s *Store) copyGroups() []Group {
	var groups []Group
	for _, group := range s.groups {
		groups = append(groups, group.clone())
	}
	slices.SortFunc(groups, func(a, b Group) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.ID, b.ID))
	})
	return groups
}

// Group returns a copy of a group.
func (s *Store) Group(id int) (Group, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	group, ok := s.groups[id]
	if !ok {
		return Group{}, false
	}
	return group.clone(), true
}

// Groups returns a copy of all groups for the file.
func (s *Store) Groups() GroupTable {
	s.mu.Lock()
	defer s.mu.Unlock()
	table := GroupTable{}
	for id, group := range s.groups {
		copied := group.clone()
		table[id] = StoredGroup{Name: copied.Name, Members: copied.Members, Scenes: copied.Scenes}
	}
	return table
}

// changeGroups runs a change of the groups and tells the browsers, if it
// returns true.
func (s *Store) changeGroups(change func() bool) bool {
	s.mu.Lock()
	changed := change()
	if changed {
		s.revision++
	}
	s.mu.Unlock()
	if changed {
		s.notify(Change{Groups: true})
	}
	return changed
}

// changeGroup does the same with one group, if it exists.
func (s *Store) changeGroup(id int, change func(*Group) bool) bool {
	return s.changeGroups(func() bool {
		group, ok := s.groups[id]
		return ok && change(group)
	})
}

// CreateGroup adds an empty group; false if the number is in use or there are
// too many groups.
func (s *Store) CreateGroup(id int, name string) bool {
	return s.changeGroups(func() bool {
		if s.groups[id] != nil || len(s.groups) >= maxGroups {
			return false
		}
		s.groups[id] = &Group{ID: id, Name: name}
		return true
	})
}

// RenameGroup changes the name of a group; false if it is unknown.
func (s *Store) RenameGroup(id int, name string) bool {
	return s.changeGroup(id, func(g *Group) bool { g.Name = name; return true })
}

// DeleteGroup forgets a group.
func (s *Store) DeleteGroup(id int) {
	s.changeGroups(func() bool {
		_, ok := s.groups[id]
		delete(s.groups, id)
		return ok
	})
}

// RemoveMember forgets that a device belongs to a group. The device itself is
// asked by the command for it.
func (s *Store) RemoveMember(group int, id string) bool {
	return s.changeGroup(group, func(g *Group) bool { return g.leave(id) })
}

// NameScene sets the name of a scene that at least one device has stored.
func (s *Store) NameScene(group, scene int, name string) bool {
	return s.changeGroup(group, func(g *Group) bool {
		stored := g.scene(scene)
		if stored == nil || stored.Name == name {
			return false
		}
		stored.Name = name
		return true
	})
}

// ForgetScene forgets that a device has stored a scene.
func (s *Store) ForgetScene(group, scene int, id string) bool {
	return s.changeGroup(group, func(g *Group) bool {
		stored := g.scene(scene)
		if stored == nil || !g.forgetScene(stored, id) {
			return false
		}
		g.dropEmptyScenes()
		return true
	})
}

// ApplyGroupAnswer applies what a device says about its groups and scenes,
// also if another program has asked. Lists are left out: Tasmota also uses
// them for the answer about a single group. It returns whether anything has
// changed.
func (s *Store) ApplyGroupAnswer(answer tasmota.GroupAnswer) bool {
	if !answer.OK() || !tasmota.ValidGroup(answer.Group) {
		return false
	}
	return s.changeGroups(func() bool {
		device := s.byShort(answer.ShortAddress)
		if device == nil || !device.Complete() || answer.Endpoint != 0 && device.GroupEndpoint() != 0 && answer.Endpoint != device.GroupEndpoint() {
			return false
		}
		group := s.groups[answer.Group]
		switch answer.Kind {
		case tasmota.GroupAdded:
			return s.join(answer.Group, device.ID)
		case tasmota.GroupRemoved:
			return group != nil && group.leave(device.ID)
		case tasmota.SceneStored:
			if group == nil || !group.Has(device.ID) || !tasmota.ValidScene(answer.Scene) {
				return false
			}
			return insert(&group.addScene(answer.Scene).Members, device.ID)
		case tasmota.SceneRemoved:
			if group == nil || group.scene(answer.Scene) == nil || !group.forgetScene(group.scene(answer.Scene), device.ID) {
				return false
			}
			group.dropEmptyScenes()
			return true
		}
		return false
	})
}

// join adds a device to a group, which is created if it is new; mu is held.
func (s *Store) join(id int, device string) bool {
	group := s.groups[id]
	if group == nil {
		if len(s.groups) >= maxGroups {
			return false
		}
		group = &Group{ID: id}
		s.groups[id] = group
	}
	return insert(&group.Members, device)
}

// SetGroupsOf applies the complete list of the groups of a device.
func (s *Store) SetGroupsOf(device string, ids []int) bool {
	return s.changeGroups(func() bool {
		changed := false
		for _, id := range slices.Sorted(maps.Keys(s.groups)) {
			if !slices.Contains(ids, id) {
				changed = s.groups[id].leave(device) || changed
			}
		}
		for _, id := range ids {
			if tasmota.ValidGroup(id) {
				changed = s.join(id, device) || changed
			}
		}
		return changed
	})
}

// SetScenesOf applies the complete list of the scenes a device has stored for
// a group.
func (s *Store) SetScenesOf(device string, group int, ids []int) bool {
	return s.changeGroup(group, func(g *Group) bool {
		changed := false
		for i := range g.Scenes {
			if !slices.Contains(ids, g.Scenes[i].ID) {
				changed = g.forgetScene(&g.Scenes[i], device) || changed
			}
		}
		for _, id := range ids {
			if tasmota.ValidScene(id) && g.Has(device) {
				changed = insert(&g.addScene(id).Members, device) || changed
			}
		}
		g.dropEmptyScenes()
		return changed
	})
}

// BeginGroupCommand marks a group as busy; false if it is unknown, already
// busy, or all groups are being read.
func (s *Store) BeginGroupCommand(id int, kind CommandKind) bool {
	return s.changeGroup(id, func(g *Group) bool {
		if g.Command.Phase == Running || s.groupsRead.Phase == Running {
			return false
		}
		g.Command = CommandStatus{Kind: kind, Phase: Running}
		return true
	})
}

// EndGroupCommand records the result of the command; "" means success.
func (s *Store) EndGroupCommand(id int, problem string) {
	s.changeGroup(id, func(g *Group) bool { g.Command = finished(g.Command.Kind, problem); return true })
}

// BeginGroupsRead marks all groups as busy; false if one is already.
func (s *Store) BeginGroupsRead() bool {
	return s.changeGroups(func() bool {
		for _, group := range s.groups {
			if group.Command.Phase == Running {
				return false
			}
		}
		if s.groupsRead.Phase == Running {
			return false
		}
		s.groupsRead = CommandStatus{Kind: ReadGroups, Phase: Running}
		return true
	})
}

// EndGroupsRead records the result; "" means success.
func (s *Store) EndGroupsRead(problem string) {
	s.changeGroups(func() bool { s.groupsRead = finished(ReadGroups, problem); return true })
}
