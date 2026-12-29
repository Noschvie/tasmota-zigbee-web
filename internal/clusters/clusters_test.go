// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

package clusters

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/noschvie/tasmota-zigbee-web/internal/state"
)

var table = state.ClusterTable{"0x000D6F00AABBCCDD": {15: {Input: []string{"0x0006", "0x0008"}, Output: []string{"0x0019"}}}}

func TestSaveAndLoad(t *testing.T) {
	dir := t.TempDir()
	file, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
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
			file, _ := Open(dir)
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
	file, err := Open(filepath.Join(t.TempDir(), "missing"))
	if err == nil || !strings.Contains(err.Error(), "not writable") {
		t.Errorf("open = %v", err)
	}
	if file.Save(table) == nil {
		t.Error("save into a missing directory succeeded")
	}
}
