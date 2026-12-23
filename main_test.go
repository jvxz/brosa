package main

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const storeManifest = `{"name":"%s","version":"1.0","update_url":"https://clients2.google.com/service/update2/crx"}`

func id(letter string) string { return strings.Repeat(letter, 32) }

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeHome sets up one browser, "helium", with one profile covering each kind of extension.
func fakeHome(t *testing.T) (home, dataDir string) {
	home = t.TempDir()
	dataDir = filepath.Join(home, "Library/Application Support/net.imput.helium")
	profile := filepath.Join(dataDir, "Default")
	write(t, filepath.Join(dataDir, "Local State"), `{"profile":{"info_cache":{"Default":{"name":"Personal"}}}}`)
	write(t, filepath.Join(profile, "Preferences"), `{}`)
	write(t, filepath.Join(profile, "Secure Preferences"), fmt.Sprintf(`{"extensions":{"settings":{
		%q:{"location":1,"path":"a/1","from_webstore":true,"disable_reasons":[]},
		%q:{"location":1,"path":"b/1","from_webstore":true,"disable_reasons":[1]},
		%q:{"location":1,"path":"c/1","from_webstore":true},
		%q:{"location":6,"path":"d/1","from_webstore":false},
		%q:{"location":4,"path":"e/1","from_webstore":false},
		%q:{"location":5,"path":"f/1"},
		%q:{"path":"gone/1"}}}}`, id("a"), id("b"), id("c"), id("d"), id("e"), id("f"), id("g")))
	ext := filepath.Join(profile, "Extensions")
	write(t, filepath.Join(ext, "a/1/manifest.json"), "\ufeff"+`{"name":"__MSG_appName__","version":"2.1","default_locale":"en"}`)
	write(t, filepath.Join(ext, "a/1/_locales/en/messages.json"), `{"appname":{"message":"Dark Mode"}}`)
	write(t, filepath.Join(ext, "b/1/manifest.json"), fmt.Sprintf(storeManifest, "Off"))
	write(t, filepath.Join(ext, "c/1/manifest.json"), fmt.Sprintf(storeManifest, "1Password – Password Manager"))
	write(t, filepath.Join(ext, "d/1/manifest.json"), fmt.Sprintf(storeManifest, "Queued"))
	write(t, filepath.Join(ext, "e/1/manifest.json"), `{"name":"Homemade","version":"0.1"}`)
	write(t, filepath.Join(ext, "f/1/manifest.json"), `{"name":"Built in","version":"1"}`)

	write(t, filepath.Join(profile, "Local Extension Settings", id("a"), "000003.log"), "local")
	write(t, filepath.Join(profile, "Local Extension Settings", id("a"), "LOCK"), "")
	write(t, filepath.Join(profile, "Sync Extension Settings", id("a"), "000003.log"), "sync")
	write(t, filepath.Join(profile, "IndexedDB", "chrome-extension_"+id("a")+"_0.indexeddb.blob", "1/00/5"), "blob")
	write(t, filepath.Join(profile, "Local Extension Settings", id("c"), "000003.log"), "vault")
	return home, dataDir
}

func brosa(t *testing.T, home, in string, args ...string) string {
	t.Helper()
	out, err := tryBrosa(home, in, args...)
	if err != nil {
		t.Fatalf("brosa %v: %v\n%s", args, err, out)
	}
	return out
}

func tryBrosa(home, in string, args ...string) (string, error) {
	var out strings.Builder
	family := fakeFamily{chromium{root: filepath.Join(home, "Library/Application Support")}}
	err := run(args, family, filepath.Join(home, ".brosa"), strings.NewReader(in), &out)
	return out.String(), err
}

func onlySnapshot(t *testing.T, home string) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(home, ".brosa"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("want exactly one file in ~/.brosa, got %v (%v)", entries, err)
	}
	return filepath.Join(home, ".brosa", entries[0].Name())
}

func TestSaveRecordsExtensions(t *testing.T) {
	home, _ := fakeHome(t)
	brosa(t, home, "", "save", "helium/default")
	snap, err := readSnapshot(onlySnapshot(t, home))
	if err != nil {
		t.Fatal(err)
	}
	want := []Extension{
		{id("c"), "1Password – Password Manager", "1.0", true, chromeWebStore, stateSkipped, false},
		{id("a"), "Dark Mode", "2.1", true, chromeWebStore, stateSaved, false},
		{id("e"), "Homemade", "0.1", true, "", stateNone, false},
		{id("b"), "Off", "1.0", false, chromeWebStore, stateNone, false},
		{id("d"), "Queued", "1.0", true, chromeWebStore, stateNone, false},
	}
	if !slices.Equal(snap.Extensions, want) {
		t.Errorf("got  %+v\nwant %+v", snap.Extensions, want)
	}
	if snap.Browser != "helium" || snap.Profile != "default" || snap.Family != "chromium" || snap.Incomplete {
		t.Errorf("wrong details: %+v", snap)
	}
}

func TestSaveCopiesStateButNotPasswordManagers(t *testing.T) {
	home, _ := fakeHome(t)
	brosa(t, home, "", "save", "helium/default")
	file := onlySnapshot(t, home)
	if info, _ := os.Stat(file); info.Mode().Perm() != 0o600 {
		t.Errorf("snapshot permissions are %v, want 0600", info.Mode().Perm())
	}

	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(tr)
		got[h.Name] = string(data)
	}
	delete(got, metadataName)
	a := "state/" + id("a")
	want := map[string]string{
		a + "/Local Extension Settings/" + id("a") + "/000003.log":                "local",
		a + "/Sync Extension Settings/" + id("a") + "/000003.log":                 "sync",
		a + "/IndexedDB/chrome-extension_" + id("a") + "_0.indexeddb.blob/1/00/5": "blob",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

func TestSaveWhileBrowserIsOpen(t *testing.T) {
	home, dataDir := fakeHome(t)
	if err := os.Symlink(fmt.Sprintf("my-mac-%d", os.Getpid()), filepath.Join(dataDir, "SingletonLock")); err != nil {
		t.Fatal(err)
	}
	if out := brosa(t, home, "", "save", "helium/default", "--force"); !strings.Contains(out, "may be incomplete") {
		t.Errorf("no warning in %q", out)
	}
	if out := brosa(t, home, "", "list"); !strings.Contains(out, "may be incomplete") {
		t.Errorf("not marked in list: %q", out)
	}
}

func TestStaleLockIsIgnored(t *testing.T) {
	home, dataDir := fakeHome(t)
	// Higher than any real process ID on macOS.
	if err := os.Symlink("my-mac-99999999", filepath.Join(dataDir, "SingletonLock")); err != nil {
		t.Fatal(err)
	}
	if out := brosa(t, home, "", "save", "helium/default"); strings.Contains(out, "Waiting") {
		t.Errorf("waited for a browser that isn't running: %q", out)
	}
}

func TestPickProfileThenList(t *testing.T) {
	home, _ := fakeHome(t)
	if out := brosa(t, home, "1\n", "save"); !strings.Contains(out, "helium/default  (Personal)") {
		t.Errorf("profile not offered: %q", out)
	}
	write(t, filepath.Join(home, ".brosa", "broken.tar.gz"), "nonsense")
	out := brosa(t, home, "", "list")
	if !strings.Contains(out, "helium/default") || !strings.Contains(out, "can't be read") {
		t.Errorf("got %q", out)
	}
}

func TestBlockedBrowserIsOnlyMentionedWhenRelevant(t *testing.T) {
	home, _ := fakeHome(t)
	chrome := filepath.Join(home, "Library/Application Support/Google/Chrome")
	write(t, filepath.Join(chrome, "Local State"), "{}")
	if err := os.Chmod(chrome, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(chrome, 0o700) })
	if out := brosa(t, home, "1\n", "save"); !strings.Contains(out, "isn't allowed to read: chrome.") {
		t.Errorf("not mentioned when choosing: %q", out)
	}
	if out := brosa(t, home, "", "save", "helium/default"); strings.Contains(out, "isn't allowed") {
		t.Errorf("mentioned when another browser was named: %q", out)
	}
}

func TestErrors(t *testing.T) {
	home, _ := fakeHome(t)
	for _, args := range [][]string{{"save", "nope/default"}, {"save"}, {"lsit"}, {"save", "--nope"}} {
		if _, err := tryBrosa(home, "", args...); err == nil {
			t.Errorf("brosa %v should fail", args)
		}
	}
}

func TestBrowserName(t *testing.T) {
	for dir, want := range map[string]string{
		"Arc/User Data": "arc", "net.imput.helium": "helium", "Google/Chrome": "chrome",
		"Google/Chrome Beta": "chrome-beta", "Microsoft Edge": "microsoft-edge", "Chromium": "chromium", "Foo/Chromium": "foo",
	} {
		if got := browserName(dir); got != want {
			t.Errorf("browserName(%q) = %q, want %q", dir, got, want)
		}
	}
}
