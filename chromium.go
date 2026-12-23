package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

const (
	chromeWebStore       = "chrome-web-store"
	chromeStoreUpdateURL = "https://clients2.google.com/service/update2/crx"
)

// Chromium's ManifestLocation values that brosa cares about.
const (
	locationUnpacked          = 4
	locationComponent         = 5
	locationCommandLine       = 8
	locationExternalComponent = 10
)

// macOS can stop brosa reading these. Without this list they'd just seem not to be installed.
var protectedBrowsers = []string{"Google/Chrome", "Microsoft Edge", "BraveSoftware/Brave-Browser", "Vivaldi", "Arc/User Data"}

// chromium finds browsers by the files they keep in root, so forks need no code of their own.
type chromium struct{ root string }

func (chromium) Name() string { return "chromium" }

func (c chromium) Profiles() (profiles []Profile, blocked []string, err error) {
	for _, dir := range protectedBrowsers {
		if _, err := os.ReadDir(filepath.Join(c.root, dir)); errors.Is(err, fs.ErrPermission) {
			blocked = append(blocked, browserName(dir))
		}
	}
	for _, pattern := range []string{"*/Local State", "*/*/Local State"} {
		found, err := fs.Glob(os.DirFS(c.root), pattern)
		if err != nil {
			return nil, nil, err
		}
		for _, f := range found {
			dataDir := filepath.Join(c.root, filepath.Dir(f))
			if slices.Contains(blocked, browserName(filepath.Dir(f))) {
				continue
			}
			ps, err := profilesIn(browserName(filepath.Dir(f)), dataDir)
			if err != nil {
				return nil, nil, err
			}
			profiles = append(profiles, ps...)
		}
	}
	slices.SortFunc(profiles, func(a, b Profile) int { return strings.Compare(a.ID(), b.ID()) })
	return profiles, blocked, nil
}

func profilesIn(browser, dataDir string) ([]Profile, error) {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return nil, err
	}
	var localState struct {
		Profile struct {
			InfoCache map[string]struct{ Name string } `json:"info_cache"`
		}
	}
	stateErr := readJSON(filepath.Join(dataDir, "Local State"), &localState)
	_, canInstall := installers[browser]
	var profiles []Profile
	for _, e := range entries {
		dir := filepath.Join(dataDir, e.Name())
		// Electron apps keep the same files as browsers, except for Extensions. New profiles don't have
		// that either until something is installed, but they can still be restored into.
		_, listed := localState.Profile.InfoCache[e.Name()]
		if !exists(filepath.Join(dir, "Extensions")) && !(canInstall && listed) || !exists(filepath.Join(dir, "Preferences")) {
			continue
		}
		if stateErr != nil {
			return nil, stateErr
		}
		profiles = append(profiles, Profile{
			Browser: browser,
			Name:    slug(e.Name()),
			Label:   localState.Profile.InfoCache[e.Name()].Name,
			Dir:     dir,
			DataDir: dataDir,
		})
	}
	return profiles, nil
}

func (chromium) Extensions(p Profile) ([]Extension, error) {
	installed := map[string]json.RawMessage{}
	for _, file := range []string{"Preferences", "Secure Preferences"} {
		var prefs struct {
			Extensions struct{ Settings map[string]json.RawMessage }
		}
		err := readJSON(filepath.Join(p.Dir, file), &prefs)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		for id, raw := range prefs.Extensions.Settings {
			installed[id] = raw
		}
	}

	var exts []Extension
	for id, raw := range installed {
		var entry struct {
			Location       int
			Path           string
			FromWebstore   bool            `json:"from_webstore"`
			DisableReasons json.RawMessage `json:"disable_reasons"` // a list, or a number in older versions
			State          *int            // only in older versions
		}
		if err := json.Unmarshal(raw, &entry); err != nil {
			return nil, fmt.Errorf("reading extension %s: %w", id, err)
		}
		switch entry.Location {
		case locationComponent, locationCommandLine, locationExternalComponent:
			continue // part of the browser
		}
		dir := entry.Path
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(p.Dir, "Extensions", dir)
		}
		if entry.Path == "" || !exists(filepath.Join(dir, "manifest.json")) {
			continue // left over from an uninstalled extension
		}
		m := readManifest(dir)
		ext := Extension{ID: id, Name: m.Name, Version: m.Version, Theme: m.Theme != nil}
		if ext.Name == "" {
			ext.Name = id
		}
		reasons := string(entry.DisableReasons)
		ext.Enabled = slices.Contains([]string{"", "null", "[]", "0"}, reasons) && (entry.State == nil || *entry.State != 0)
		// Helium doesn't set from_webstore on queued installs, so check the update address too.
		if entry.FromWebstore || entry.Location != locationUnpacked && m.UpdateURL == chromeStoreUpdateURL {
			ext.Store = chromeWebStore
		}
		exts = append(exts, ext)
	}
	slices.SortFunc(exts, func(a, b Extension) int {
		return strings.Compare(strings.ToLower(a.Name)+a.ID, strings.ToLower(b.Name)+b.ID)
	})
	return exts, nil
}

func (chromium) StatePaths(p Profile, id string) ([]string, error) {
	if !validID.MatchString(id) {
		return nil, nil // it could be a pattern that matches other extensions
	}
	var paths []string
	for _, pattern := range []string{
		"Local Extension Settings/" + id,
		"Sync Extension Settings/" + id,
		"IndexedDB/chrome-extension_" + id + "_*",
	} {
		found, err := fs.Glob(os.DirFS(p.Dir), pattern)
		if err != nil {
			return nil, err
		}
		paths = append(paths, found...)
	}
	return paths, nil
}

func (chromium) OwnsPath(id, path string) bool {
	return validID.MatchString(id) &&
		(strings.HasPrefix(path, "Local Extension Settings/"+id+"/") ||
			strings.HasPrefix(path, "Sync Extension Settings/"+id+"/") ||
			strings.HasPrefix(path, "IndexedDB/chrome-extension_"+id+"_"))
}

var validID = regexp.MustCompile(`^[a-p]{32}$`)

// Running checks the process named in the lock, because a crash can leave the lock behind.
func (chromium) Running(p Profile) bool {
	target, err := os.Readlink(filepath.Join(p.DataDir, "SingletonLock")) // "hostname-pid"
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(target[strings.LastIndex(target, "-")+1:])
	if err != nil || pid <= 0 {
		return false
	}
	err = syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

type manifest struct {
	Name          string
	Version       string
	UpdateURL     string `json:"update_url"`
	DefaultLocale string `json:"default_locale"`
	Theme         json.RawMessage
}

// readManifest returns what it can. Chromium allows comments in manifests, which Go can't parse.
func readManifest(dir string) manifest {
	var m manifest
	if err := readJSON(filepath.Join(dir, "manifest.json"), &m); err != nil {
		return manifest{}
	}
	if key, ok := strings.CutPrefix(m.Name, "__MSG_"); ok {
		key = strings.TrimSuffix(key, "__")
		m.Name = ""
		var messages map[string]struct{ Message string }
		readJSON(filepath.Join(dir, "_locales", m.DefaultLocale, "messages.json"), &messages)
		for k, v := range messages {
			if strings.EqualFold(k, key) {
				m.Name = v.Message
			}
		}
	}
	return m
}

// browserName turns a data folder such as "Arc/User Data" or "net.imput.helium" into "arc" or "helium".
func browserName(dir string) string {
	dir = filepath.ToSlash(dir)
	dir = strings.TrimSuffix(strings.TrimSuffix(dir, "/User Data"), "/Chromium")
	name := dir[strings.LastIndex(dir, "/")+1:]
	if !strings.Contains(name, " ") {
		name = name[strings.LastIndex(name, ".")+1:]
	}
	return slug(name)
}

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string) string {
	return strings.Trim(notSlug.ReplaceAllString(strings.ToLower(s), "-"), "-")
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\ufeff")), v); err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	return nil
}
