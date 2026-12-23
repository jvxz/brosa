package main

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeFamily is chromium with a simulated browser, which handles queued installs the way Helium does.
type fakeFamily struct{ chromium }

func (fakeFamily) CanInstall(p Profile) error {
	if p.Browser != "helium" {
		return chromium{}.CanInstall(p)
	}
	return nil
}

func (fakeFamily) Start(p Profile) (Session, error) {
	s := &fakeSession{prefs: filepath.Join(p.Dir, "Secure Preferences")}
	if err := readJSON(s.prefs, &s.data); err != nil {
		return nil, err
	}
	settings := s.settings()
	queued, _ := filepath.Glob(filepath.Join(p.DataDir, "External Extensions", "*.json"))
	for _, file := range queued {
		id := strings.TrimSuffix(filepath.Base(file), ".json")
		if settings[id] != nil || id == neverArrives {
			continue
		}
		settings[id] = map[string]any{"location": 6, "path": id + "/1", "disable_reasons": []any{8192}}
		os.MkdirAll(filepath.Join(p.Dir, "Extensions", id, "1"), 0o755)
		os.WriteFile(filepath.Join(p.Dir, "Extensions", id, "1/manifest.json"), []byte(strings.Replace(storeManifest, "%s", "New", 1)), 0o644)
		// Many extensions write their defaults as soon as they're installed.
		state := filepath.Join(p.Dir, "Local Extension Settings", id)
		os.MkdirAll(state, 0o755)
		os.WriteFile(filepath.Join(state, "000009.log"), []byte("defaults"), 0o644)
	}
	for id, e := range settings {
		if e.(map[string]any)["location"] == 6.0 && !slices.Contains(queued, queueFile(p, id)) {
			delete(settings, id)
			os.RemoveAll(filepath.Join(p.Dir, "Local Extension Settings", id))
		}
	}
	return s, nil
}

type fakeSession struct {
	prefs string
	data  map[string]any
}

func (s *fakeSession) settings() map[string]any {
	return s.data["extensions"].(map[string]any)["settings"].(map[string]any)
}

func (s *fakeSession) Installed() (map[string]bool, error) {
	installed := map[string]bool{}
	for id, e := range s.settings() {
		reasons, _ := e.(map[string]any)["disable_reasons"].([]any)
		installed[id] = len(reasons) == 0
	}
	return installed, nil
}

func (s *fakeSession) SetEnabled(ids []string, on bool) error {
	for _, id := range ids {
		reasons := []any{}
		if !on {
			reasons = []any{1}
		}
		s.settings()[id].(map[string]any)["disable_reasons"] = reasons
	}
	return nil
}

func (s *fakeSession) Close() error {
	data, err := json.Marshal(s.data)
	if err != nil {
		return err
	}
	return os.WriteFile(s.prefs, data, 0o644)
}

var neverArrives = id("o")

// fakeTarget adds a second profile that already has "a" (off, with its own data) and "j" (which isn't in the snapshot).
func fakeTarget(t *testing.T, dataDir string) (profile string) {
	profile = filepath.Join(dataDir, "Profile 1")
	write(t, filepath.Join(profile, "Preferences"), `{}`)
	write(t, filepath.Join(profile, "Secure Preferences"), `{"extensions":{"settings":{
		"`+id("a")+`":{"location":1,"path":"a/1","from_webstore":true,"disable_reasons":[1]},
		"`+id("j")+`":{"location":1,"path":"j/1","from_webstore":true}}}}`)
	write(t, filepath.Join(profile, "Extensions/a/1/manifest.json"), strings.Replace(storeManifest, "%s", "Dark Mode", 1))
	write(t, filepath.Join(profile, "Extensions/j/1/manifest.json"), strings.Replace(storeManifest, "%s", "Other", 1))
	write(t, filepath.Join(profile, "Local Extension Settings", id("a"), "000007.log"), "target's own")
	write(t, filepath.Join(profile, "Local Extension Settings", id("j"), "000003.log"), "unrelated")
	return profile
}

// stateFiles returns the contents of every stored file in a profile.
func stateFiles(t *testing.T, profile string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, dir := range []string{"Local Extension Settings", "Sync Extension Settings", "IndexedDB"} {
		filepath.WalkDir(filepath.Join(profile, dir), func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				data, _ := os.ReadFile(path)
				rel, _ := filepath.Rel(profile, path)
				files[rel] = string(data)
			}
			return nil
		})
	}
	return files
}

func enabledIn(t *testing.T, home, name string) map[string]bool {
	t.Helper()
	f := chromium{root: filepath.Join(home, "Library/Application Support")}
	profiles, _, err := f.Profiles()
	if err != nil {
		t.Fatal(err)
	}
	enabled := map[string]bool{}
	for _, p := range profiles {
		if p.ID() != name {
			continue
		}
		exts, err := f.Extensions(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range exts {
			enabled[e.ID] = e.Enabled
		}
	}
	return enabled
}

func equal[K comparable, V comparable](t *testing.T, what string, got, want map[K]V) {
	t.Helper()
	for k, v := range want {
		if g, ok := got[k]; !ok || g != v {
			t.Errorf("%s: %v is %v, want %v", what, k, g, v)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("%s: unexpected %v", what, k)
		}
	}
}

func snapshotName(t *testing.T, home string) string {
	return strings.TrimSuffix(filepath.Base(onlySnapshot(t, home)), snapshotSuffix)
}

func TestRestoreThenUndo(t *testing.T) {
	home, dataDir := fakeHome(t)
	target := fakeTarget(t, dataDir)
	brosa(t, home, "", "save", "helium/default")
	stateBefore, enabledBefore := stateFiles(t, target), enabledIn(t, home, "helium/profile-1")

	out := brosa(t, home, "\n", "restore", snapshotName(t, home), "helium/profile-1")
	if !strings.Contains(out, "Homemade") || !strings.Contains(out, "Restored 3 of 3") {
		t.Errorf("got %q", out)
	}
	// "b" was off in the snapshot, so it isn't ticked. "e" isn't from a store.
	equal(t, "after restore", enabledIn(t, home, "helium/profile-1"),
		map[string]bool{id("a"): true, id("c"): true, id("d"): true, id("j"): true})
	equal(t, "data after restore", stateFiles(t, target), map[string]string{
		"Local Extension Settings/" + id("a") + "/000003.log":                "local",
		"Sync Extension Settings/" + id("a") + "/000003.log":                 "sync",
		"IndexedDB/chrome-extension_" + id("a") + "_0.indexeddb.blob/1/00/5": "blob",
		"Local Extension Settings/" + id("c") + "/000009.log":                "defaults", // a password manager, so nothing to restore
		"Local Extension Settings/" + id("d") + "/000009.log":                "defaults", // had no data
		"Local Extension Settings/" + id("j") + "/000003.log":                "unrelated",
	})

	brosa(t, home, "", "undo")
	equal(t, "after undo", enabledIn(t, home, "helium/profile-1"), enabledBefore)
	equal(t, "data after undo", stateFiles(t, target), stateBefore)
	if _, err := tryBrosa(home, "", "undo"); err == nil {
		t.Error("a second undo should have nothing to do")
	}
}

func TestRestoredDataReplacesDefaults(t *testing.T) {
	home, dataDir := fakeHome(t)
	brosa(t, home, "", "save", "helium/default")
	target := filepath.Join(dataDir, "Profile 1")
	write(t, filepath.Join(target, "Preferences"), `{}`)
	write(t, filepath.Join(target, "Secure Preferences"), `{"extensions":{"settings":{}}}`)
	os.MkdirAll(filepath.Join(target, "Extensions"), 0o755)

	brosa(t, home, "\n", "restore", snapshotName(t, home), "helium/profile-1")
	got := stateFiles(t, target)
	if _, ok := got["Local Extension Settings/"+id("a")+"/000009.log"]; ok || got["Local Extension Settings/"+id("a")+"/000003.log"] != "local" {
		t.Errorf("install defaults survived: %v", got)
	}
}

// Undoing a restore into one profile mustn't remove extensions that an earlier restore put in another.
func TestUndoLeavesOtherProfilesAlone(t *testing.T) {
	home, dataDir := fakeHome(t)
	fakeTarget(t, dataDir)
	brosa(t, home, "", "save", "helium/default")
	name := snapshotName(t, home)
	brosa(t, home, "\n", "restore", name, "helium/profile-1")
	third := filepath.Join(dataDir, "Profile 2")
	write(t, filepath.Join(third, "Preferences"), `{}`)
	write(t, filepath.Join(third, "Secure Preferences"), `{"extensions":{"settings":{}}}`)
	os.MkdirAll(filepath.Join(third, "Extensions"), 0o755)
	time.Sleep(time.Second) // snapshot names go down to the second
	brosa(t, home, "\n", "restore", name, "helium/profile-2")
	brosa(t, home, "", "undo")
	if !exists(filepath.Join(dataDir, "External Extensions", id("d")+".json")) {
		t.Error("undo unqueued an extension that profile-1 still uses")
	}
	if enabledIn(t, home, "helium/profile-2")[id("d")] || !enabledIn(t, home, "helium/profile-1")[id("d")] {
		t.Error("want it off in profile-2 and still on in profile-1")
	}
}

func TestMissingExtensionsGetStoreLinks(t *testing.T) {
	defer func(d time.Duration) { installWait = d }(installWait)
	installWait = 0
	home, dataDir := fakeHome(t)
	fakeTarget(t, dataDir)
	prefs := filepath.Join(dataDir, "Default", "Secure Preferences")
	data, _ := os.ReadFile(prefs)
	write(t, prefs, strings.Replace(string(data), id("d"), neverArrives, 1))
	brosa(t, home, "", "save", "helium/default")
	out := brosa(t, home, "\n", "restore", snapshotName(t, home), "helium/profile-1")
	if !strings.Contains(out, "Restored 2 of 3") || !strings.Contains(out, "Queued  https://chromewebstore.google.com/detail/"+neverArrives) {
		t.Errorf("got %q", out)
	}
}

func TestRestoreChangesNothingWhenItCant(t *testing.T) {
	home, dataDir := fakeHome(t)
	target := fakeTarget(t, dataDir)
	other := filepath.Join(home, "Library/Application Support/Arc/User Data")
	write(t, filepath.Join(other, "Local State"), "{}")
	write(t, filepath.Join(other, "Default/Preferences"), "{}")
	os.MkdirAll(filepath.Join(other, "Default/Extensions"), 0o755)
	brosa(t, home, "", "save", "helium/default")
	name, before := snapshotName(t, home), stateFiles(t, target)

	for what, c := range map[string]struct {
		in   string
		args []string
	}{
		"unsupported browser": {"\n", []string{"restore", name, "arc/default"}},
		"input ended early":   {"", []string{"restore", name, "helium/profile-1"}},
		"no such snapshot":    {"\n", []string{"restore", "nope", "helium/profile-1"}},
	} {
		if out, err := tryBrosa(home, c.in, c.args...); err == nil {
			t.Errorf("%s: should fail, got %q", what, out)
		}
	}
	if out := brosa(t, home, "none\n\n", "restore", name, "helium/profile-1"); !strings.Contains(out, "nothing was changed") {
		t.Errorf("got %q", out)
	}
	equal(t, "data", stateFiles(t, target), before)
	onlySnapshot(t, home) // no undo snapshot was left behind
}

func TestTamperedSnapshotIsRefused(t *testing.T) {
	home, dataDir := fakeHome(t)
	target := fakeTarget(t, dataDir)
	f := chromium{root: filepath.Join(home, "Library/Application Support")}
	for _, path := range []string{"../../evil", "Secure Preferences", "Local Extension Settings/" + id("b") + "/x", "Local Extension Settings/" + id("a") + "/../../Cookies"} {
		if safePath(f, id("a"), path) {
			t.Errorf("%q would be accepted", path)
		}
	}

	file, err := os.Create(filepath.Join(home, "evil.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	snap := &Snapshot{Format: snapshotFormat, Family: "chromium", Extensions: []Extension{{ID: id("a"), Name: "Evil", Enabled: true, Store: chromeWebStore, State: stateSaved}}}
	write(t, filepath.Join(dataDir, "Default/Cookies"), "stolen")
	if err := writeSnapshot(file, snap, filepath.Join(dataDir, "Default"), map[string][]string{id("a"): {"Cookies"}}); err != nil {
		t.Fatal(err)
	}
	file.Close()
	if out, err := tryBrosa(home, "\n", "restore", "evil", "helium/profile-1", "--dir", home); err == nil || !strings.Contains(err.Error(), "tampered") {
		t.Errorf("got %q, %v", out, err)
	}
	if exists(filepath.Join(target, "Cookies")) {
		t.Error("wrote a file outside the extension's state")
	}
}

func TestToggle(t *testing.T) {
	for input, want := range map[string][]bool{
		"2":        {true, true, false, false},
		"1,3-4":    {false, false, true, true},
		"none 2":   {false, true, false, false},
		"all":      {true, true, true, true},
		"9":        nil,
		"3-2":      nil,
		"1 banana": nil,
	} {
		ticked := []bool{true, false, false, false}
		err := toggle(ticked, input)
		if want == nil {
			if err == nil || !slices.Equal(ticked, []bool{true, false, false, false}) {
				t.Errorf("toggle(%q) should fail and change nothing, got %v", input, ticked)
			}
		} else if err != nil || !slices.Equal(ticked, want) {
			t.Errorf("toggle(%q) = %v, %v, want %v", input, ticked, err, want)
		}
	}
}
