// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package files

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/noschvie/tasmota-zigbee-web/internal/knx"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
)

var table = state.ClusterTable{"0x000D6F00AABBCCDD": {15: {Input: []string{"0x0006", "0x0008"}, Output: []string{"0x0019"}}}}

func TestSaveAndLoad(t *testing.T) {
	dir := t.TempDir()
	if err := Check(dir); err != nil {
		t.Fatal(err)
	}
	file := Clusters(dir)
	if got, err := file.Load(); err != nil || len(got) != 0 {
		t.Errorf("missing file = %v, %v", got, err)
	}
	for _, want := range []state.ClusterTable{{}, table} { // the second replaces the first
		if err := file.Save(want); err != nil {
			t.Fatal(err)
		}
		if got, err := file.Load(); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("loaded %v, %v, want %v", got, err, want)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("temporary files left: %v", entries)
	}
}

func TestInvalidFileIsKept(t *testing.T) {
	for name, data := range map[string]string{"damaged": `{"version":1,"dev`, "newer": `{"version":2,"devices":{}}`} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "clusters.json")
			if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			file := Clusters(dir)
			if _, err := file.Load(); err == nil {
				t.Fatal("invalid file accepted")
			}
			if err := file.Save(table); err != nil {
				t.Fatal(err)
			}
			if kept, _ := os.ReadFile(path + ".invalid"); string(kept) != data {
				t.Errorf("kept %q", kept)
			}
		})
	}
}

func TestDirectoryProblems(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	err := Check(dir)
	if err == nil || !strings.Contains(err.Error(), "not writable") {
		t.Errorf("open = %v", err)
	}
	if Clusters(dir).Save(table) == nil {
		t.Error("save into a missing directory succeeded")
	}
}

func TestGroups(t *testing.T) {
	dir := t.TempDir()
	want := state.GroupTable{100: {Name: "Living room", Members: []string{"0x000D6F00AABBCCDD"},
		Scenes: []state.Scene{{ID: 1, Name: "Evening", Members: []string{"0x000D6F00AABBCCDD"}}}}, 7: {}}
	if err := Groups(dir).Save(want); err != nil {
		t.Fatal(err)
	}
	if got, err := Groups(dir).Load(); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("loaded %v, %v, want %v", got, err, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "clusters.json")); err == nil {
		t.Error("groups saved as clusters")
	}
}

func TestKNX(t *testing.T) {
	const id = "0x000D6F00AABBCCDD"
	for name, test := range map[string]struct {
		ref  string
		want knx.Ref
	}{
		"only an address": {`"1/1/1"`, knx.At("1/1/1")},
		"old names":       {`{"datapoint":"id","address":"1/1/1"}`, knx.Ref{ID: "id", Address: "1/1/1"}},
		"new names":       {`{"id":"id","datapointId":"GA-417","ga":"1/1/1"}`, knx.Ref{ID: "id", DatapointID: "GA-417", Address: "1/1/1"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "knx.json")
			if err := os.WriteFile(file, []byte(`{"version":1,"links":{"`+id+`":{"switch":`+test.ref+`,"onBrightness":20}}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			want := knx.Links{id: {Switch: test.want, OnBrightness: 20}}
			for range 2 { // the file, then what was saved
				if got, err := KNX(dir).Load(); err != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("loaded %v, %v, want %v", got, err, want)
				}
				if err := KNX(dir).Save(want); err != nil {
					t.Fatal(err)
				}
			}
			saved, err := os.ReadFile(file)
			if err != nil || !strings.Contains(string(saved), `"ga": "1/1/1"`) || strings.Contains(string(saved), `"address"`) {
				t.Errorf("saved %s, %v", saved, err)
			}
		})
	}
}

// The files of a version with one bridge move to the first one, once.
func TestAdopt(t *testing.T) {
	dir := t.TempDir()
	if err := Clusters(dir).Save(table); err != nil {
		t.Fatal(err)
	}
	links := knx.Links{"0x000D6F00AABBCCDD": {Switch: knx.At("1/1/1")}}
	if err := KNX(dir).Save(links); err != nil {
		t.Fatal(err)
	}
	first, err := Bridge(dir, "tasmota_A")
	if err != nil {
		t.Fatal(err)
	}
	if moved, err := Adopt(dir, first); err != nil || !reflect.DeepEqual(moved, []string{"clusters.json", "knx.json"}) {
		t.Errorf("moved %v, %v", moved, err)
	}
	if got, err := KNX(first).Load(); err != nil || !reflect.DeepEqual(got, links) {
		t.Errorf("links = %v, %v", got, err)
	}
	second, _ := Bridge(dir, "tasmota_B")
	if moved, err := Adopt(dir, second); err != nil || len(moved) != 0 {
		t.Errorf("moved again: %v, %v", moved, err)
	}
	// Nothing is overwritten.
	if err := Clusters(dir).Save(state.ClusterTable{}); err != nil {
		t.Fatal(err)
	}
	if moved, err := Adopt(dir, first); err == nil || len(moved) != 0 {
		t.Errorf("overwritten: %v, %v", moved, err)
	}
	if got, _ := Clusters(first).Load(); !reflect.DeepEqual(got, table) {
		t.Errorf("clusters = %v", got)
	}
}
