// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package files keeps in JSON files what the bridge does not store: the
// clusters of the devices, which it reports only while pairing and on a probe,
// the groups with their names and scenes, and the KNX group addresses. Every
// bridge has a directory of its own with the name of its topic.
package files

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"

	"github.com/noschvie/tasmota-zigbee-web/internal/knx"
	"github.com/noschvie/tasmota-zigbee-web/internal/state"
)

// version is the format of the files.
const version = 1

// File is a file in the data directory: {"version":1,"<field>":…}.
type File[T any] struct{ path, field string }

// Clusters is the file with the clusters by IEEE address and endpoint.
func Clusters(dir string) File[state.ClusterTable] {
	return File[state.ClusterTable]{filepath.Join(dir, "clusters.json"), "devices"}
}

// Groups is the file with the groups by number.
func Groups(dir string) File[state.GroupTable] {
	return File[state.GroupTable]{filepath.Join(dir, "groups.json"), "groups"}
}

// KNX is the file with the group addresses by IEEE address.
func KNX(dir string) File[knx.Links] {
	return File[knx.Links]{filepath.Join(dir, "knx.json"), "links"}
}

// Bridge returns the directory of a bridge below dir and creates it.
func Bridge(dir, topic string) (string, error) {
	path := filepath.Join(dir, topic)
	return path, os.MkdirAll(path, 0o750)
}

// Adopt moves the files of older versions, which knew only one bridge, from
// dir to the directory of this bridge. Files that are there already stay.
func Adopt(dir, bridgeDir string) (moved []string, err error) {
	for _, name := range []string{"clusters.json", "groups.json", "knx.json"} {
		from, to := filepath.Join(dir, name), filepath.Join(bridgeDir, name)
		if _, missing := os.Lstat(from); errors.Is(missing, fs.ErrNotExist) {
			continue
		}
		if _, missing := os.Lstat(to); !errors.Is(missing, fs.ErrNotExist) {
			err = errors.Join(err, fmt.Errorf("%s is not used, because %s exists", from, to))
			continue
		}
		if failed := os.Rename(from, to); failed != nil {
			err = errors.Join(err, failed)
			continue
		}
		moved = append(moved, name)
	}
	return moved, err
}

// Check reports whether files can be saved in dir, which must exist.
func Check(dir string) error {
	probe, err := os.CreateTemp(dir, "write-test-*")
	if err != nil {
		return fmt.Errorf("the data directory is not writable: %w", err)
	}
	return errors.Join(probe.Close(), os.Remove(probe.Name()))
}

// Load reads the file; a missing file is an empty table. A file that cannot be
// understood is kept with the ending .invalid, so that Save does not destroy it.
func (f File[T]) Load() (table T, err error) {
	data, err := os.ReadFile(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return table, nil
	}
	if err != nil {
		return table, err
	}
	if err = f.decode(data, &table); err != nil {
		var empty T
		return empty, errors.Join(fmt.Errorf("%s: %w", f.path, err), os.Rename(f.path, f.path+".invalid"))
	}
	return table, nil
}

func (f File[T]) decode(data []byte, table *T) error {
	var content map[string]json.RawMessage
	if err := json.Unmarshal(data, &content); err != nil {
		return err
	}
	if v := string(content["version"]); v != strconv.Itoa(version) {
		return fmt.Errorf("unknown version %q", v)
	}
	if content[f.field] == nil {
		return nil
	}
	return json.Unmarshal(content[f.field], table)
}

// Save replaces the file atomically: a crash leaves the old or the new one.
func (f File[T]) Save(table T) (err error) {
	data, err := json.MarshalIndent(map[string]any{"version": version, f.field: table}, "", "  ")
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(f.path), filepath.Base(f.path)+"-*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(temp.Name())
		}
	}()
	_, err = temp.Write(append(data, '\n'))
	if err == nil {
		err = temp.Sync()
	}
	if err = errors.Join(err, temp.Close()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), f.path)
}
