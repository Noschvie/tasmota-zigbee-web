// SPDX-FileCopyrightText: 2026 Noschvie
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package clusters keeps the clusters of the devices in a JSON file, because
// the bridge reports them only while pairing and on a probe.
package clusters

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/noschvie/tasmota-zigbee-web/internal/state"
)

// version is the format of the file.
const version = 1

type content struct {
	Version int                `json:"version"`
	Devices state.ClusterTable `json:"devices"` // by IEEE address and endpoint
}

// File is the cluster file in the data directory.
type File struct{ path string }

// Open returns the file clusters.json in dir, which must exist and be writable.
func Open(dir string) (File, error) {
	probe, err := os.CreateTemp(dir, "write-test-*")
	if err != nil {
		return File{filepath.Join(dir, "clusters.json")}, fmt.Errorf("the data directory is not writable: %w", err)
	}
	return File{filepath.Join(dir, "clusters.json")}, errors.Join(probe.Close(), os.Remove(probe.Name()))
}

// Load reads the file; a missing file is an empty table. A file that cannot be
// understood is kept as clusters.json.invalid, so that Save does not destroy it.
func (f File) Load() (state.ClusterTable, error) {
	data, err := os.ReadFile(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c content
	if err = json.Unmarshal(data, &c); err == nil && c.Version != version {
		err = fmt.Errorf("unknown version %d", c.Version)
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("%s: %w", f.path, err), os.Rename(f.path, f.path+".invalid"))
	}
	return c.Devices, nil
}

// Save replaces the file atomically: a crash leaves the old or the new one.
func (f File) Save(table state.ClusterTable) (err error) {
	data, err := json.MarshalIndent(content{version, table}, "", "  ")
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(f.path), "clusters-*.tmp")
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
