package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRealHelium saves, restores and undoes in the real browser, using throwaway profiles.
// It downloads extensions, so it only runs with: BROSA_TEST_HELIUM=1 go test -run RealHelium -v
func TestRealHelium(t *testing.T) {
	if os.Getenv("BROSA_TEST_HELIUM") == "" {
		t.Skip("set BROSA_TEST_HELIUM=1 to run")
	}
	const npmx, scroll, theme = "lbhjgfgpnlihfmobnohoipeljollhlnb", "dbofniohnfjigodceiebfkcfdhncnici", "bkkmolkhemgaeaeggcmfbghljjjoofoh"
	const oldTheme = "aghfnjkcakhmadgdomlmlhhaocbkloab"
	all := []string{npmx, scroll, theme}

	newHome := func() (chromium, string) {
		root := filepath.Join(t.TempDir(), "Library/Application Support")
		dataDir := filepath.Join(root, "net.imput.helium")
		write(t, filepath.Join(dataDir, "Local State"), `{"profile":{"last_used":"Default","last_active_profiles":["Default","Profile 1"],"info_cache":{"Default":{"name":"A"},"Profile 1":{"name":"B"}}}}`)
		for _, name := range []string{"Default", "Profile 1"} {
			// The same choices a real profile has after Helium's welcome screen.
			write(t, filepath.Join(dataDir, name, "Preferences"), `{"helium":{"completed_onboarding":true,"services":{"user_consented":true,"schema_version":3}}}`)
		}
		return chromium{root: root}, dataDir
	}
	inBrowser := func(f chromium, dataDir, name string, do func(*chromiumSession)) {
		t.Helper()
		s, err := f.Start(Profile{Browser: "helium", Name: slug(name), Dir: filepath.Join(dataDir, name), DataDir: dataDir})
		if err != nil {
			t.Fatal(err)
		}
		do(s.(*chromiumSession))
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	cli := func(f chromium, dir, in string, args ...string) {
		t.Helper()
		var out strings.Builder
		if err := run(args, f, dir, strings.NewReader(in), &out); err != nil {
			t.Fatalf("brosa %v: %v\n%s", args, err, out.String())
		}
		t.Logf("brosa %v\n%s", args, out.String())
	}
	installed := func(s *chromiumSession) map[string]bool {
		t.Helper()
		got, err := s.Installed()
		if err != nil {
			t.Fatal(err)
		}
		mine := map[string]bool{}
		for _, id := range append(all, oldTheme) {
			if on, ok := got[id]; ok {
				mine[id] = on
			}
		}
		return mine
	}
	const openDB = `new Promise((done, fail) => {
		const r = indexedDB.open("brosa", 1);
		r.onupgradeneeded = () => r.result.createObjectStore("s");
		r.onsuccess = () => done(r.result); r.onerror = () => fail(r.error);
	})`

	snapshots := t.TempDir()
	from, fromData := newHome()
	if err := from.Queue(Profile{Browser: "helium", DataDir: fromData}, all); err != nil {
		t.Fatal(err)
	}
	inBrowser(from, fromData, "Default", func(s *chromiumSession) {
		if failed, err := switchOn(s, all, &strings.Builder{}); err != nil || len(failed) > 0 {
			t.Fatalf("setting up: %v %v", failed, err)
		}
		page, err := s.openPage("chrome-extension://" + npmx + "/manifest.json")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.eval(page, `(async () => {
			await new Promise(r => setTimeout(r, 500));
			await chrome.storage.local.set({brosa: "local"});
			await chrome.storage.sync.set({brosa: "sync"});
			const db = await `+openDB+`;
			await new Promise(done => {
				const tx = db.transaction("s", "readwrite");
				tx.objectStore("s").put("indexeddb", "brosa");
				tx.oncomplete = done;
			});
			db.close();
		})()`, nil); err != nil {
			t.Fatal(err)
		}
	})
	cli(from, snapshots, "", "save", "helium/default")
	files, _ := snapshotFiles(snapshots)
	name := strings.TrimSuffix(filepath.Base(files[0]), snapshotSuffix)

	to, toData := newHome()
	target := Profile{Browser: "helium", Dir: filepath.Join(toData, "Profile 1"), DataDir: toData}
	if err := to.Queue(target, []string{oldTheme}); err != nil {
		t.Fatal(err)
	}
	inBrowser(to, toData, "Profile 1", func(s *chromiumSession) {
		if failed, err := switchOn(s, []string{oldTheme}, &strings.Builder{}); err != nil || len(failed) > 0 {
			t.Fatalf("setting up the old theme: %v %v", failed, err)
		}
	})
	tabs := filepath.Join(toData, "Profile 1/Sessions/Session_1")
	write(t, tabs, "open tabs")
	cli(to, snapshots, "\n", "restore", name, "helium/profile-1")
	if data, _ := os.ReadFile(tabs); string(data) != "open tabs" {
		t.Errorf("open tabs weren't kept: %q", data)
	}
	if _, windows, err := readWindows(target); err != nil || string(windows["last_active_profiles"]) != `["Default","Profile 1"]` || string(windows["last_used"]) != `"Default"` {
		t.Errorf("open profiles changed: %s %s (%v)", windows["last_used"], windows["last_active_profiles"], err)
	}

	inBrowser(to, toData, "Profile 1", func(s *chromiumSession) {
		equal(t, "after restore", installed(s), map[string]bool{npmx: true, scroll: true, theme: true})
		page, err := s.openPage("chrome-extension://" + npmx + "/manifest.json")
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]string
		if err := s.eval(page, `(async () => {
			await new Promise(r => setTimeout(r, 500));
			const db = await `+openDB+`;
			const stored = await new Promise(done => {
				const r = db.transaction("s").objectStore("s").get("brosa");
				r.onsuccess = () => done(r.result ?? "missing");
			});
			db.close();
			return {
				local: (await chrome.storage.local.get("brosa")).brosa ?? "missing",
				sync: (await chrome.storage.sync.get("brosa")).brosa ?? "missing",
				indexeddb: stored,
			};
		})()`, &got); err != nil {
			t.Fatal(err)
		}
		equal(t, "restored data", got, map[string]string{"local": "local", "sync": "sync", "indexeddb": "indexeddb"})
	})

	// Helium deleted the old theme, and won't fetch it again because this test queued it.
	// Forget that, to match a theme installed from the Web Store.
	prefs := filepath.Join(target.Dir, "Preferences")
	var data map[string]any
	if err := readJSON(prefs, &data); err != nil {
		t.Fatal(err)
	}
	uninstalled, _ := data["extensions"].(map[string]any)["external_uninstalls"].([]any)
	if len(uninstalled) != 1 || uninstalled[0] != oldTheme {
		t.Fatalf("Helium uninstalled %v, want only the old theme", uninstalled)
	}
	delete(data["extensions"].(map[string]any), "external_uninstalls")
	edited, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	write(t, prefs, string(edited))

	cli(to, snapshots, "", "undo")
	inBrowser(to, toData, "Profile 1", func(s *chromiumSession) {
		equal(t, "after undo", installed(s), map[string]bool{oldTheme: true})
	})
	for path := range stateFiles(t, filepath.Join(toData, "Profile 1")) {
		for _, id := range all {
			if strings.Contains(path, id) {
				t.Errorf("data left after undo: %s", path)
			}
		}
	}
	cli(to, snapshots, "\n", "restore", name, "helium/profile-1")
	inBrowser(to, toData, "Profile 1", func(s *chromiumSession) {
		equal(t, "after restoring again", installed(s), map[string]bool{npmx: true, scroll: true, theme: true})
	})
}
