package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// Browsers that queued installs have been tested in. See docs/adr/0004-queue-installs-and-switch-on-together.md.
var installers = map[string]struct{ app, updateURL string }{
	// Helium replaces the Web Store's address with this placeholder in its own code, so an update could change it.
	"helium": {"Helium", "https://update-url-to-be-replaced.qjz9zk"},
}

func (chromium) CanInstall(p Profile) error {
	if _, ok := installers[p.Browser]; !ok {
		return fmt.Errorf("brosa can only restore into Helium for now, not %s. Nothing was changed", p.Browser)
	}
	_, err := browserBinary(p.Browser)
	return err
}

func browserBinary(browser string) (string, error) {
	app := installers[browser].app
	home, _ := os.UserHomeDir()
	for _, dir := range []string{"/Applications", filepath.Join(home, "Applications")} {
		if path := filepath.Join(dir, app+".app", "Contents", "MacOS", app); exists(path) {
			return path, nil
		}
	}
	return "", fmt.Errorf("%s isn't in your Applications folder", app)
}

func queueFile(p Profile, id string) string {
	return filepath.Join(p.DataDir, "External Extensions", id+".json")
}

func (chromium) Queued(p Profile, id string) bool { return exists(queueFile(p, id)) }

func (chromium) Queue(p Profile, ids []string) error {
	for _, id := range ids {
		if !validID.MatchString(id) {
			return fmt.Errorf("%q isn't an extension ID", id)
		}
		data, err := json.Marshal(map[string]string{"external_update_url": installers[p.Browser].updateURL})
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(queueFile(p, id)), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(queueFile(p, id), data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func (chromium) Unqueue(p Profile, ids []string) error {
	for _, id := range ids {
		if !validID.MatchString(id) {
			return fmt.Errorf("%q isn't an extension ID", id)
		}
		if err := os.Remove(queueFile(p, id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// chromiumSession talks to a browser over the DevTools protocol, through a pipe only brosa has.
type chromiumSession struct {
	profile Profile
	windows map[string]json.RawMessage // which profiles were open, from windowKeys
	cmd     *exec.Cmd
	exited  chan struct{}
	stop    chan os.Signal
	close   func() error
	write   *os.File
	read    *os.File
	buf     *bufio.Reader
	mu      sync.Mutex // Ctrl+C closes the browser from another goroutine
	lastID  int
	page    string // the session ID of the extensions page
}

func (chromium) Start(p Profile) (Session, error) {
	binary, err := browserBinary(p.Browser)
	if err != nil {
		return nil, err
	}
	_, windows, err := readWindows(p)
	if err != nil {
		return nil, err
	}
	if err := keepTabs(p); err != nil {
		return nil, err
	}
	theirRead, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	read, theirWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	s := &chromiumSession{profile: p, windows: windows, write: write, read: read, buf: bufio.NewReader(read), exited: make(chan struct{}), stop: make(chan os.Signal, 1)}
	s.close = sync.OnceValue(s.shutDown)
	s.cmd = exec.Command(binary, "--user-data-dir="+p.DataDir, "--profile-directory="+filepath.Base(p.Dir),
		"--no-startup-window", "--no-first-run", "--no-default-browser-check", "--remote-debugging-pipe")
	s.cmd.ExtraFiles = []*os.File{theirRead, theirWrite}    // Chromium expects these as files 3 and 4
	s.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // so Ctrl+C reaches brosa, which closes it properly
	err = s.cmd.Start()
	theirRead.Close()
	theirWrite.Close()
	if err != nil {
		return nil, errors.Join(err, restoreTabs(p))
	}
	go func() {
		s.cmd.Wait()
		close(s.exited)
	}()
	signal.Notify(s.stop, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		if _, stopped := <-s.stop; stopped {
			s.Close()
			fmt.Fprintln(os.Stderr, "\nStopped partway. Run \"brosa undo\" to go back.")
			os.Exit(130)
		}
	}()
	if err := s.open(); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

// open checks that the browser is using the right profile, then opens its extensions page.
func (s *chromiumSession) open() error {
	version, err := s.openPage("chrome://version")
	if err != nil {
		return err
	}
	var path string
	if err := s.eval(version, `new Promise(done => {
		const check = () => {
			const path = document.querySelector("#profile_path")?.textContent.trim();
			path ? done(path) : setTimeout(check, 100);
		};
		check();
	})`, &path); err != nil {
		return err
	}
	want, err := os.Stat(s.profile.Dir)
	if err != nil {
		return err
	}
	if got, err := os.Stat(path); err != nil || !os.SameFile(got, want) {
		return fmt.Errorf("%s opened a different profile (%s), so its extensions were left alone", s.profile.Browser, path)
	}
	s.page, err = s.openPage("chrome://extensions")
	if err != nil {
		return err
	}
	return s.eval(s.page, `new Promise(done => {
		const check = () => globalThis.chrome?.management ? done() : setTimeout(check, 100);
		check();
	})`, nil)
}

func (s *chromiumSession) Installed() (map[string]bool, error) {
	var installed map[string]bool
	err := s.eval(s.page, `chrome.management.getAll().then(all => Object.fromEntries(all.map(e => [e.id, e.enabled])))`, &installed)
	return installed, err
}

// SetEnabled ignores extensions that refuse, so callers should check Installed afterwards.
func (s *chromiumSession) SetEnabled(ids []string, on bool) error {
	if len(ids) == 0 {
		return nil
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	return s.eval(s.page, fmt.Sprintf(`Promise.allSettled(%s.map(id => chrome.management.setEnabled(id, %t))).then(() => {})`, list, on), nil)
}

func (s *chromiumSession) Close() error { return s.close() }

func (s *chromiumSession) shutDown() error {
	defer signal.Stop(s.stop)
	s.call("", "Browser.close", nil, nil) // the reply can be lost as the browser closes
	select {
	case <-s.exited:
	case <-time.After(15 * time.Second):
		s.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-s.exited:
		case <-time.After(15 * time.Second):
			return fmt.Errorf("%s didn't close. Quit it, then try again", s.profile.Browser)
		}
	}
	s.write.Close()
	s.read.Close()
	return errors.Join(restoreTabs(s.profile), restoreWindows(s.profile, s.windows))
}

func (s *chromiumSession) openPage(url string) (session string, err error) {
	var target struct{ TargetID string }
	if err := s.call("", "Target.createTarget", map[string]any{"url": url, "background": true}, &target); err != nil {
		return "", err
	}
	var attached struct{ SessionID string }
	if err := s.call("", "Target.attachToTarget", map[string]any{"targetId": target.TargetID, "flatten": true}, &attached); err != nil {
		return "", err
	}
	// Evaluating anything can fail while the page is still loading, so retry until it's ready.
	for start := time.Now(); ; time.Sleep(100 * time.Millisecond) {
		var ready bool
		err := s.eval(attached.SessionID, `location.href !== "about:blank" && document.readyState === "complete"`, &ready)
		if err == nil && ready {
			return attached.SessionID, nil
		}
		if time.Since(start) > 20*time.Second {
			return "", errors.Join(fmt.Errorf("%s didn't open %s", s.profile.Browser, url), err)
		}
		select {
		case <-s.exited:
			return "", errors.Join(fmt.Errorf("%s closed unexpectedly", s.profile.Browser), err)
		default:
		}
	}
}

func (s *chromiumSession) eval(session, js string, result any) error {
	var reply struct {
		Result           struct{ Value json.RawMessage }
		ExceptionDetails *struct {
			Text      string
			Exception struct{ Description string }
		}
	}
	params := map[string]any{"expression": js, "awaitPromise": true, "returnByValue": true, "userGesture": true}
	if err := s.call(session, "Runtime.evaluate", params, &reply); err != nil {
		return err
	}
	if e := reply.ExceptionDetails; e != nil {
		return fmt.Errorf("%s: %s %s", s.profile.Browser, e.Text, e.Exception.Description)
	}
	if result == nil {
		return nil
	}
	return json.Unmarshal(reply.Result.Value, result)
}

// call sends one message and waits for its reply. Messages are JSON, each ending in a zero byte.
func (s *chromiumSession) call(session, method string, params, result any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastID++
	message := map[string]any{"id": s.lastID, "method": method}
	if params != nil {
		message["params"] = params
	}
	if session != "" {
		message["sessionId"] = session
	}
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	if _, err := s.write.Write(append(data, 0)); err != nil {
		return fmt.Errorf("%s closed unexpectedly: %w", s.profile.Browser, err)
	}
	if err := s.read.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
		return err
	}
	for {
		data, err := s.buf.ReadBytes(0)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return fmt.Errorf("%s stopped responding (%s)", s.profile.Browser, method)
		} else if err != nil {
			return fmt.Errorf("%s closed unexpectedly: %w", s.profile.Browser, err)
		}
		var reply struct {
			ID     int
			Result json.RawMessage
			Error  *struct{ Message string }
		}
		if err := json.Unmarshal(data[:len(data)-1], &reply); err != nil {
			return err
		}
		if reply.ID != s.lastID {
			continue // an event, or a late reply
		}
		if reply.Error != nil {
			return fmt.Errorf("%s: %s: %s", s.profile.Browser, method, reply.Error.Message)
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(reply.Result, result)
	}
}

// Chromium remembers the tabs from its last run. brosa's own run would replace them,
// so keepTabs sets them aside and restoreTabs puts them back.
func keepTabs(p Profile) error {
	tabs, kept := filepath.Join(p.Dir, "Sessions"), filepath.Join(p.Dir, "Sessions.brosa")
	if exists(kept) {
		return fmt.Errorf("an earlier run was interrupted, and the tabs that were open then are in %q. Swap that folder with Sessions beside it if tabs are missing, or delete it. Then try again", kept)
	}
	if !exists(tabs) {
		return nil
	}
	partial := kept + ".partial"
	if err := os.RemoveAll(partial); err != nil {
		return err
	}
	if err := os.CopyFS(partial, os.DirFS(tabs)); err != nil {
		return fmt.Errorf("keeping your open tabs: %w", err)
	}
	return os.Rename(partial, kept)
}

func restoreTabs(p Profile) error {
	tabs, kept := filepath.Join(p.Dir, "Sessions"), filepath.Join(p.Dir, "Sessions.brosa")
	if !exists(kept) {
		return nil
	}
	if err := os.RemoveAll(tabs); err != nil {
		return err
	}
	return os.Rename(kept, tabs)
}

// Local State's profile settings that decide which profiles open next time. brosa's own run changes them.
var windowKeys = []string{"last_used", "last_active_profiles"}

func readWindows(p Profile) (localState, windows map[string]json.RawMessage, err error) {
	if err := readJSON(filepath.Join(p.DataDir, "Local State"), &localState); err != nil {
		return nil, nil, err
	}
	if raw, ok := localState["profile"]; ok {
		err = json.Unmarshal(raw, &windows)
	}
	return localState, windows, err
}

func restoreWindows(p Profile, before map[string]json.RawMessage) error {
	localState, now, err := readWindows(p)
	if err != nil || now == nil {
		return err
	}
	for _, key := range windowKeys {
		if value, ok := before[key]; ok {
			now[key] = value
		}
	}
	if localState["profile"], err = json.Marshal(now); err != nil {
		return err
	}
	data, err := json.Marshal(localState)
	if err != nil {
		return err
	}
	path := filepath.Join(p.DataDir, "Local State")
	if err := os.WriteFile(path+".brosa", data, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".brosa", path)
}
