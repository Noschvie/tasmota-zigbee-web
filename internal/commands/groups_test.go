// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package commands

import (
	"errors"
	"slices"
	"testing"

	"github.com/noschvie/tasmota-zigbee-web/internal/simbridge"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
	"github.com/noschvie/tasmota-zigbee-web/internal/tasmota"
)

const (
	shelf = "0x000D6F0000000005"
	plug  = "0x000D6F0000000006"
	alone = "0x000D6F0000000007"
)

// startGroups has a lamp, a shelf (a lamp without color temperature), a plug
// and a lamp that does not answer.
func startGroups(t *testing.T, prepare func(*simbridge.Bridge, *Timeouts)) fixture {
	t.Helper()
	f := startWith(t, nil, func(b *simbridge.Bridge, timeouts *Timeouts) {
		off, on, level := 0, 1, 200
		b.Join(simbridge.Device{Short: "0x0005", IEEE: shelf, Name: "Shelf", Power: &on, Dimmer: &level, Config: []string{"L01.1"}})
		b.Join(simbridge.Device{Short: "0x0006", IEEE: plug, Name: "Plug", Power: &off, MaxGroups: 1})
		b.Join(simbridge.Device{Short: "0x0007", IEEE: alone, Name: "Off at the wall", Power: &off, Silent: true})
		if prepare != nil {
			prepare(b, timeouts)
		}
	})
	f.eventually(t, "all devices", func() bool {
		return !slices.ContainsFunc([]string{shelf, plug, alone}, func(id string) bool { d := f.device(id); return !d.Complete() || d.Power == nil }) &&
			f.device(shelf).Light != nil
	})
	return f
}

func (f fixture) group(id int) state.Group {
	group, _ := f.store.Group(id)
	return group
}

// runGroup starts an action and returns its error text.
func (f fixture) runGroup(t *testing.T, id int, err error) string {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	f.eventually(t, "group result", func() bool { return f.group(id).Command.Phase != state.Running })
	return f.group(id).Command.Error
}

func (f fixture) expect(t *testing.T, id int, err error, want string) {
	t.Helper()
	if got := f.runGroup(t, id, err); got != want {
		t.Errorf("got %q, want %q; commands %v", got, want, f.bridge.Commands())
	}
}

func TestGroupOfDevices(t *testing.T) {
	f := startGroups(t, nil)
	if err := f.CreateGroup(100, "Living room"); err != nil {
		t.Fatal(err)
	}
	f.expect(t, 100, f.AddMembers(100, []string{lamp, shelf, plug}), "")
	if got := f.group(100); !slices.Equal(got.Members, []string{shelf, plug, lamp}) {
		t.Fatalf("group = %+v", got)
	}
	if f.sent(`ZbSend {"Device":"0xE1A7","Endpoint":15,"Send":{"AddGroup":100}}`) != 1 {
		t.Errorf("commands = %v", f.bridge.Commands())
	}

	f.expect(t, 100, f.GroupPower(100, tasmota.PowerOn), "")
	if !*f.device(lamp).Power || !*f.device(shelf).Power || !*f.device(plug).Power || f.sent(`ZbSend {"Group":100,"Send":{"Power":"on"}}`) != 1 {
		t.Errorf("not all are on; commands %v", f.bridge.Commands())
	}
	// Only the devices with this value count.
	f.expect(t, 100, f.GroupDimmer(100, 40), "")
	if *f.device(lamp).Dimmer != 102 || *f.device(shelf).Dimmer != 102 {
		t.Errorf("brightness %d, %d", *f.device(lamp).Dimmer, *f.device(shelf).Dimmer)
	}
	f.expect(t, 100, f.GroupColorTemperature(100, 300), "")

	f.expect(t, 100, f.RemoveMember(100, plug), "")
	if f.group(100).Has(plug) {
		t.Error("the plug still belongs to the group")
	}
	f.expect(t, 100, f.RemoveGroup(100), "")
	if _, ok := f.store.Group(100); ok || f.sent(`ZbSend {"Device":"0x0005","Send":{"RemoveGroup":100}}`) != 1 {
		t.Errorf("group not removed: %v", f.bridge.Commands())
	}
	f.eventually(t, "saved groups", func() bool { table := f.groups.Load(); return table != nil && len(*table) == 0 })
}

func TestGroupReadback(t *testing.T) {
	f := startGroups(t, func(b *simbridge.Bridge, _ *Timeouts) { b.SetOption("SetOption116", "ON") })
	if err := f.CreateGroup(100, "Living room"); err != nil {
		t.Fatal(err)
	}
	f.expect(t, 100, f.AddMembers(100, []string{lamp, shelf}), "")
	f.expect(t, 100, f.GroupPower(100, tasmota.PowerOn), "")
	if f.sent(`ZbSend {"Group":100,"Read":{"Power":true}}`) != 1 {
		t.Errorf("commands = %v", f.bridge.Commands())
	}
}

func TestGroupProblems(t *testing.T) {
	f := startGroups(t, nil)
	for id, name := range map[int]string{100: "A", 101: "B"} {
		if err := f.CreateGroup(id, name); err != nil {
			t.Fatal(err)
		}
	}
	f.expect(t, 100, f.GroupPower(100, tasmota.PowerOn), "The group has no device for this command.")
	f.expect(t, 100, f.AddMembers(100, []string{alone, plug, lamp}), "No answer from Off at the wall.")
	f.expect(t, 101, f.AddMembers(101, []string{plug, lamp}), "Plug: the device cannot store more groups.")
	if !slices.Equal(f.group(100).Members, []string{plug, lamp}) || !slices.Equal(f.group(101).Members, []string{lamp}) {
		t.Errorf("groups = %+v", f.store.Groups())
	}

	// A device that is known to be a member, but follows no longer.
	f.store.ApplyGroupAnswer(tasmota.GroupAnswer{ShortAddress: "0x0005", Kind: tasmota.GroupAdded, Group: 100})
	f.expect(t, 100, f.GroupPower(100, tasmota.PowerOn), "No answer from Shelf.")
	f.expect(t, 100, f.GroupColorTemperature(100, 700), "Still another value reported by Lamp.")

	// A member without power keeps the group; one that the bridge no longer
	// knows does not.
	on := true
	f.store.ApplyGroupAnswer(tasmota.GroupAnswer{ShortAddress: "0x0007", Kind: tasmota.GroupAdded, Group: 100})
	f.store.Report(tasmota.DeviceReport{ShortAddress: "0x0007", Reachable: &on})
	f.expect(t, 100, f.RemoveGroup(100), "No answer from Off at the wall.")
	if got := f.group(100); !slices.Equal(got.Members, []string{alone}) {
		t.Errorf("group = %+v", got)
	}
	f.store.SetDeviceList([]tasmota.DeviceRef{{ShortAddress: "0xE1A7"}})
	f.expect(t, 100, f.RemoveGroup(100), "")
	if _, ok := f.store.Group(100); ok {
		t.Error("group not removed")
	}

	for name, err := range map[string]error{
		"number":       f.CreateGroup(0, "X"),
		"used":         f.CreateGroup(101, "X"),
		"name":         f.CreateGroup(5, " "),
		"no device":    f.AddMembers(101, nil),
		"toggle":       f.GroupPower(101, tasmota.PowerToggle),
		"brightness":   f.GroupDimmer(101, 101),
		"scene":        f.RecallScene(101, 9),
		"scene's name": f.StoreScene(101, 0, ""),
	} {
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := f.GroupPower(7, tasmota.PowerOn); !errors.Is(err, ErrUnknownGroup) {
		t.Errorf("unknown group: %v", err)
	}
	f.bridge.SetOnline(false)
	f.eventually(t, "offline", func() bool { return !f.store.Bridge().Controllable() })
	if err := f.GroupPower(101, tasmota.PowerOn); !errors.Is(err, ErrUnavailable) {
		t.Errorf("offline: %v", err)
	}
}

func TestScenes(t *testing.T) {
	f := startGroups(t, nil)
	if err := f.CreateGroup(300, "Living room"); err != nil {
		t.Fatal(err)
	}
	f.expect(t, 300, f.AddMembers(300, []string{lamp, shelf}), "")
	f.expect(t, 300, f.StoreScene(300, 0, "Evening"), "")
	want := []state.Scene{{ID: 1, Name: "Evening", Members: []string{shelf, lamp}}}
	if got := f.group(300).Scenes; len(got) != 1 || got[0].Name != "Evening" || !slices.Equal(got[0].Members, want[0].Members) {
		t.Fatalf("scenes = %+v", got)
	}
	f.expect(t, 300, f.GroupPower(300, tasmota.PowerOff), "")
	f.expect(t, 300, f.GroupDimmer(300, 10), "")

	// The lamp was off and at 120 of 254, the shelf on and at 200.
	f.expect(t, 300, f.RecallScene(300, 1), "")
	if *f.device(lamp).Power || !*f.device(shelf).Power || *f.device(lamp).Dimmer != 120 || *f.device(shelf).Dimmer != 200 {
		t.Errorf("lamp %+v, shelf %+v", f.device(lamp), f.device(shelf))
	}

	// Stored again: same number and name, new values.
	f.expect(t, 300, f.GroupPower(300, tasmota.PowerOn), "")
	f.expect(t, 300, f.StoreScene(300, 1, ""), "")
	f.expect(t, 300, f.GroupPower(300, tasmota.PowerOff), "")
	f.expect(t, 300, f.RecallScene(300, 1), "")
	if got := f.group(300).Scenes; len(got) != 1 || got[0].Name != "Evening" || !*f.device(lamp).Power {
		t.Errorf("scenes = %+v", got)
	}

	// A device that joins later does not have the scene and is not waited for.
	f.expect(t, 300, f.AddMembers(300, []string{plug}), "")
	f.expect(t, 300, f.RecallScene(300, 1), "")
	if err := f.RenameScene(300, 1, "Night"); err != nil || f.group(300).Scenes[0].Name != "Night" {
		t.Errorf("rename: %v", err)
	}
	f.expect(t, 300, f.StoreScene(300, 0, "All"), "")
	if got := f.group(300).Scenes; len(got) != 2 || got[1].ID != 2 || len(got[1].Members) != 3 {
		t.Errorf("scenes = %+v", got)
	}
	// Whoever leaves the group loses the scenes.
	f.expect(t, 300, f.RemoveMember(300, lamp), "")
	if got := f.group(300).Scenes; !slices.Equal(got[0].Members, []string{shelf}) {
		t.Errorf("scenes = %+v", got)
	}
	f.expect(t, 300, f.RemoveScene(300, 1), "")
	if got := f.group(300).Scenes; len(got) != 1 || got[0].ID != 2 {
		t.Errorf("scenes = %+v", got)
	}
	f.eventually(t, "saved scenes", func() bool { table := f.groups.Load(); return table != nil && len((*table)[300].Scenes) == 1 })
}

// Groups and scenes made with other programs are found, and those that are
// gone are dropped.
func TestReadGroups(t *testing.T) {
	f := startGroups(t, func(b *simbridge.Bridge, _ *Timeouts) {
		off := 0
		b.Join(simbridge.Device{Short: "0x0006", IEEE: plug, Name: "Plug", Power: &off, Groups: map[int]map[int]simbridge.Scene{
			200: {3: {Power: &off}}, 201: {}}})
	})
	f.store.CreateGroup(100, "Old")
	f.store.ApplyGroupAnswer(tasmota.GroupAnswer{ShortAddress: "0x0006", Kind: tasmota.GroupAdded, Group: 100})
	if err := f.ReadGroups(); err != nil {
		t.Fatal(err)
	}
	if err := f.GroupPower(100, tasmota.PowerOn); !errors.Is(err, ErrBusy) {
		t.Errorf("command while the groups are read: %v", err)
	}
	f.eventually(t, "all groups", func() bool { return f.store.Snapshot().GroupsRead.Phase != state.Running })
	// The other silent device is not known to have anything to switch.
	if got := f.store.Snapshot().GroupsRead.Error; got != "No answer from Off at the wall, Quiet." && got != "No answer from Off at the wall." {
		t.Errorf("result = %q", got)
	}
	groups := f.store.Groups()
	if len(groups) != 3 || len(groups[100].Members) != 0 || !slices.Equal(groups[201].Members, []string{plug}) ||
		len(groups[200].Scenes) != 1 || groups[200].Scenes[0].ID != 3 {
		t.Errorf("groups = %+v", groups)
	}
	// Its scene 3 stays as it is.
	f.expect(t, 200, f.StoreScene(200, 0, "New"), "")
	if got := f.group(200).Scenes; len(got) != 2 || got[0].ID != 1 {
		t.Errorf("scenes = %+v", got)
	}
}

func TestRemovedDeviceLeavesGroups(t *testing.T) {
	f := startGroups(t, func(_ *simbridge.Bridge, timeouts *Timeouts) { timeouts.Leave = 1 })
	if err := f.CreateGroup(100, "Living room"); err != nil {
		t.Fatal(err)
	}
	f.expect(t, 100, f.AddMembers(100, []string{lamp, shelf}), "")
	if err := f.Remove(shelf); err != nil {
		t.Fatal(err)
	}
	f.eventually(t, "removal", func() bool { _, _, ok := f.store.Device(shelf); return !ok })
	if got := f.group(100).Members; !slices.Equal(got, []string{lamp}) {
		t.Errorf("members = %v", got)
	}
}
