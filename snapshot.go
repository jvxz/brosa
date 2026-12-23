package main

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	snapshotFormat = 1
	snapshotSuffix = ".tar.gz"
	metadataName   = "snapshot.json" // always the first entry, so listing doesn't unpack the rest
)

type Snapshot struct {
	Format     int         `json:"format"`
	Family     string      `json:"family"`
	Browser    string      `json:"browser"`
	Profile    string      `json:"profile"`
	Created    time.Time   `json:"created"`
	Incomplete bool        `json:"incomplete,omitempty"` // saved while the browser was open
	Undo       *Undo       `json:"undo,omitempty"`       // set if this was taken just before a restore
	Extensions []Extension `json:"extensions"`
}

// Undo lists the IDs of the extensions a restore was about to change.
type Undo struct {
	Queued     []string `json:"queued"`
	SwitchedOn []string `json:"switchedOn"` // already installed or queued, but off
	Replaced   []string `json:"replaced"`   // had their state replaced
}

// Matched against names, so that beta and nightly versions are covered too.
var passwordManagers = []string{"password", "bitwarden", "dashlane", "enpass", "keepass", "keeper", "lastpass", "nordpass", "padloc", "passbolt", "passwarden", "proton pass", "psono", "roboform", "zoho vault"}

func isPasswordManager(e Extension) bool {
	name := strings.ToLower(e.Name)
	for _, word := range passwordManagers {
		if strings.Contains(name, word) {
			return true
		}
	}
	return false
}

// saveSnapshot writes a snapshot of p into dir and returns its path.
func saveSnapshot(f Family, p Profile, dir string, now time.Time, incomplete bool, undo *Undo) (string, *Snapshot, error) {
	exts, err := f.Extensions(p)
	if err != nil {
		return "", nil, err
	}
	state := map[string][]string{}
	for i, e := range exts {
		paths, err := f.StatePaths(p, e.ID)
		if err != nil {
			return "", nil, err
		}
		switch {
		case len(paths) == 0:
			exts[i].State = stateNone
		case isPasswordManager(e):
			exts[i].State = stateSkipped
		default:
			exts[i].State = stateSaved
			state[e.ID] = paths
		}
	}
	snap := &Snapshot{
		Format: snapshotFormat, Family: f.Name(), Browser: p.Browser, Profile: p.Name,
		Created: now, Incomplete: incomplete, Undo: undo, Extensions: exts,
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	// A save that was stopped partway leaves its file behind, and it can hold logins.
	leftovers, _ := filepath.Glob(filepath.Join(dir, ".saving-*"))
	for _, file := range leftovers {
		if info, err := os.Stat(file); err == nil && now.Sub(info.ModTime()) > 10*time.Minute { // or it may still be in use
			os.Remove(file)
		}
	}
	tmp, err := os.CreateTemp(dir, ".saving-*") // readable only by the current user
	if err != nil {
		return "", nil, err
	}
	defer os.Remove(tmp.Name())
	err = writeSnapshot(tmp, snap, p.Dir, state)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return "", nil, err
	}
	name := fmt.Sprintf("%s-%s-%s", p.Browser, p.Name, now.Format("2006-01-02-150405"))
	if undo != nil {
		name += "-undo"
	}
	dest := filepath.Join(dir, name+snapshotSuffix)
	return dest, snap, os.Rename(tmp.Name(), dest)
}

func writeSnapshot(w io.Writer, snap *Snapshot, profileDir string, state map[string][]string) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	add := func(name string, data []byte) error {
		h := &tar.Header{Name: name, Mode: 0o600, Size: int64(len(data)), ModTime: snap.Created}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}

	meta, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	if err := add(metadataName, meta); err != nil {
		return err
	}
	for _, e := range snap.Extensions {
		for _, root := range state[e.ID] {
			err := fs.WalkDir(os.DirFS(profileDir), root, func(name string, d fs.DirEntry, err error) error {
				// Files can disappear mid-copy if the browser is open.
				if snap.Incomplete && errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				if err != nil || !d.Type().IsRegular() || d.Name() == "LOCK" {
					return err
				}
				data, err := os.ReadFile(filepath.Join(profileDir, name))
				if snap.Incomplete && errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				if err != nil {
					return err
				}
				return add(path.Join("state", e.ID, name), data)
			})
			if err != nil {
				return err
			}
		}
	}
	return errors.Join(tw.Close(), gz.Close())
}

func readSnapshot(file string) (*Snapshot, error) {
	snap, _, err := openSnapshot(file, nil)
	return snap, err
}

// extensionState maps an extension's ID to its files, by path within the profile.
type extensionState map[string]map[string][]byte

// openSnapshot reads a snapshot's details, and the state of the extensions in ids.
// Loading that state into memory shows the whole file is sound before anything gets changed.
func openSnapshot(file string, ids []string) (*Snapshot, extensionState, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, nil, err
	}
	tr := tar.NewReader(gz)
	h, err := tr.Next()
	if err != nil {
		return nil, nil, err
	}
	if h.Name != metadataName {
		return nil, nil, errors.New("not a brosa snapshot")
	}
	var snap Snapshot
	if err := json.NewDecoder(tr).Decode(&snap); err != nil {
		return nil, nil, err
	}
	if snap.Format != snapshotFormat {
		return nil, nil, fmt.Errorf("format %d isn't supported by this version of brosa", snap.Format)
	}
	if len(ids) == 0 {
		return &snap, nil, nil
	}

	state := extensionState{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return &snap, state, nil
		}
		if err != nil {
			return nil, nil, err
		}
		parts := strings.SplitN(h.Name, "/", 3) // state/<id>/<path>
		if len(parts) != 3 || !slices.Contains(ids, parts[1]) {
			continue
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return nil, nil, err
		}
		if state[parts[1]] == nil {
			state[parts[1]] = map[string][]byte{}
		}
		state[parts[1]][parts[2]] = data
	}
}
