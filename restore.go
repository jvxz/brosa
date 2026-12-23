package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// How long to wait for the next change before giving up on the rest.
var installWait = 45 * time.Second

func restore(f Family, args []string, dir string, force bool, in *bufio.Reader, out io.Writer) error {
	file, err := chooseSnapshot(args, dir, in, out)
	if err != nil {
		return err
	}
	snap, err := readSnapshot(file)
	if err != nil {
		return fmt.Errorf("reading %s: %w", file, err)
	}
	if snap.Family != f.Name() {
		return fmt.Errorf("this snapshot is from a %s browser, which brosa can't restore yet", snap.Family)
	}
	p, err := chooseProfile(f, args[min(1, len(args)):], in, out)
	if err != nil {
		return err
	}
	if err := f.CanInstall(p); err != nil {
		return err
	}
	chosen, err := chooseExtensions(snap, in, out)
	if err != nil {
		return err
	}
	if len(chosen) == 0 {
		fmt.Fprintln(out, "Nothing chosen, so nothing was changed.")
		return nil
	}

	open := waitForClose(f, p, force, "restoring can corrupt or lose its data", out)
	current, err := f.Extensions(p)
	if err != nil {
		return err
	}
	shared, elsewhere, err := otherProfiles(f, p)
	if err != nil {
		return err
	}
	var plan Undo
	var queue, on []string
	for _, e := range chosen {
		i := slices.IndexFunc(current, func(c Extension) bool { return c.ID == e.ID })
		if i < 0 && !f.Queued(p, e.ID) {
			queue = append(queue, e.ID)
		}
		if _, ok := elsewhere[e.ID]; i < 0 && !f.Queued(p, e.ID) && !ok {
			plan.Queued = append(plan.Queued, e.ID)
		} else if i < 0 || !current[i].Enabled {
			plan.SwitchedOn = append(plan.SwitchedOn, e.ID)
		}
		if i < 0 || !current[i].Enabled {
			on = append(on, e.ID)
		}
		if e.State == stateSaved && i >= 0 && isPasswordManager(current[i]) {
			fmt.Fprintf(out, "Keeping the data %s already has, because undo snapshots leave out password managers.\n", current[i].Name)
		} else if e.State == stateSaved {
			plan.Replaced = append(plan.Replaced, e.ID)
		}
	}
	state, err := loadState(f, file, plan.Replaced)
	if err != nil {
		return err
	}
	undoFile, _, err := saveSnapshot(f, p, dir, time.Now(), open, &plan)
	if err != nil {
		return fmt.Errorf("nothing was changed, because the undo snapshot failed: %w", err)
	}

	// From here on, the profile is being changed.
	missing, err := apply(f, p, open, func() error { return f.Queue(p, queue) },
		on, nil, plan.Replaced, state, out)
	if err != nil {
		return fmt.Errorf("the restore didn't finish: %w\nRun it again, or run \"brosa undo\" to go back", err)
	}
	if open {
		fmt.Fprintf(out, "Data restored for %d extensions. To install the rest, quit %s and run this again.\n", len(plan.Replaced), p.Browser)
		return nil
	}

	fmt.Fprintf(out, "Restored %d of %d extensions into %s. You can open it now.\n", len(chosen)-len(missing), len(chosen), p.ID())
	if len(missing) > 0 {
		fmt.Fprintln(out, "These couldn't be installed or switched on. Try adding them yourself:")
		for _, e := range chosen {
			if slices.Contains(missing, e.ID) {
				fmt.Fprintf(out, "  %s  %s\n", e.Name, storeLink(e.ID))
			}
		}
	}
	if shared && len(queue) > 0 {
		fmt.Fprintf(out, "%s's other profiles also get newly installed extensions, switched off.\n", p.Browser)
	}
	fmt.Fprintf(out, "To go back, run \"brosa undo\". Your earlier data is in %s\n", undoFile)
	return nil
}

func undo(f Family, dir string, force bool, out io.Writer) error {
	files, err := snapshotFiles(dir)
	if err != nil {
		return err
	}
	var file string
	var snap, earlier *Snapshot
	for _, path := range files {
		s, err := readSnapshot(path)
		if err == nil && s.Undo != nil && (snap == nil || s.Created.After(snap.Created)) {
			file, snap, earlier = path, s, snap
		} else if err == nil && s.Undo != nil && (earlier == nil || s.Created.After(earlier.Created)) {
			earlier = s
		}
	}
	if snap == nil {
		return errors.New("there's no restore to undo")
	}
	p, err := chooseProfile(f, []string{snap.Browser + "/" + snap.Profile}, nil, out)
	if err != nil {
		return err
	}
	open := waitForClose(f, p, force, "undoing can corrupt or lose its data", out)
	state, err := loadState(f, file, snap.Undo.Replaced)
	if err != nil {
		return err
	}
	current, err := f.Extensions(p)
	if err != nil {
		return err
	}
	_, elsewhere, err := otherProfiles(f, p)
	if err != nil {
		return err
	}
	// Unqueuing removes an extension from every profile, so only switch it off if another one is using it.
	off := Undo{SwitchedOn: slices.Clone(snap.Undo.SwitchedOn)}
	for _, id := range snap.Undo.Queued {
		if elsewhere[id] {
			off.SwitchedOn = append(off.SwitchedOn, id)
		} else {
			off.Queued = append(off.Queued, id)
		}
	}
	// Switching on a theme makes the browser switch off the last one, then delete it a little later.
	var theme Extension
	var queue, on []string
	for _, e := range snap.Extensions {
		i := slices.IndexFunc(current, func(c Extension) bool { return c.ID == e.ID })
		if !e.Theme || !e.Enabled || i >= 0 && current[i].Enabled {
			continue
		}
		theme, on = e, []string{e.ID}
		if i < 0 && e.Store != "" && !f.Queued(p, e.ID) {
			queue = on
		}
	}
	left, err := apply(f, p, open, func() error { return errors.Join(f.Unqueue(p, off.Queued), f.Queue(p, queue)) },
		on, &off, snap.Undo.Replaced, state, out)
	if err != nil {
		return fmt.Errorf("the undo didn't finish: %w\nRun it again to retry", err)
	}
	if open {
		fmt.Fprintf(out, "Data put back. To finish, quit %s and run this again.\n", p.Browser)
		return nil
	}
	if i := slices.Index(left, theme.ID); i >= 0 {
		left = slices.Delete(left, i, i+1)
		fmt.Fprintf(out, "Your earlier theme couldn't be switched back on. Try adding it yourself: %s  %s\n", theme.Name, storeLink(theme.ID))
	}
	if len(left) > 0 {
		return fmt.Errorf("the data was put back, but these extensions couldn't be removed or switched off: %s", strings.Join(left, ", "))
	}
	fmt.Fprintf(out, "Put %s back to how it was on %s.\n", p.ID(), snap.Created.Local().Format("2 Jan 2006 at 15:04"))
	var kept []string
	for _, e := range current {
		had := slices.ContainsFunc(snap.Extensions, func(s Extension) bool { return s.ID == e.ID })
		if !had && slices.Contains(off.SwitchedOn, e.ID) {
			kept = append(kept, e.Name)
		}
	}
	if len(kept) > 0 {
		fmt.Fprintf(out, "Switched off rather than removed, because removing them could affect other profiles: %s\n", strings.Join(kept, ", "))
	}
	if earlier != nil {
		fmt.Fprintf(out, "There was an earlier restore into %s/%s. To reverse that too, run \"brosa undo\" again.\n", earlier.Browser, earlier.Profile)
	}
	return os.Remove(file) // everything in it is back in the profile
}

// otherProfiles reports whether p's browser has other profiles, and which extensions are on or off in them.
func otherProfiles(f Family, p Profile) (shared bool, enabled map[string]bool, err error) {
	profiles, _, err := f.Profiles()
	if err != nil {
		return false, nil, err
	}
	enabled = map[string]bool{}
	for _, other := range profiles {
		if other.DataDir != p.DataDir || other.Dir == p.Dir {
			continue
		}
		shared = true
		exts, err := f.Extensions(other)
		if err != nil {
			return false, nil, err
		}
		for _, e := range exts {
			enabled[e.ID] = enabled[e.ID] || e.Enabled
		}
	}
	return shared, enabled, nil
}

func storeLink(id string) string { return "https://chromewebstore.google.com/detail/" + id }

// apply changes which extensions are installed and switched on, then replaces their state.
// State goes last, because extensions can overwrite it with defaults when they're first installed.
// It returns the extensions the browser didn't change as asked.
func apply(f Family, p Profile, open bool, queue func() error, on []string, off *Undo, replace []string, state extensionState, out io.Writer) (failed []string, err error) {
	if err := queue(); err != nil {
		return nil, err
	}
	if !open && (len(on) > 0 || off != nil && len(off.Queued)+len(off.SwitchedOn) > 0) {
		fmt.Fprintf(out, "Starting %s to change its extensions. Windows may appear, but leave them alone until this finishes.\n", p.Browser)
		s, err := f.Start(p)
		if err != nil {
			return nil, err
		}
		if off != nil {
			failed, err = switchOff(s, *off)
		}
		if err == nil && len(on) > 0 {
			var more []string
			more, err = switchOn(s, on, out)
			failed = append(failed, more...)
		}
		if err := errors.Join(err, s.Close()); err != nil {
			return nil, err
		}
	}
	return failed, replaceState(f, p, replace, state)
}

// switchOn waits for extensions to arrive and switches them on.
func switchOn(s Session, ids []string, out io.Writer) (failed []string, err error) {
	arrived, err := waitFor(s, ids, func(installed map[string]bool, id string) bool {
		_, ok := installed[id]
		return ok
	})
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(out, "%d of %d ready, switching them on...\n", len(arrived), len(ids))
	if err := s.SetEnabled(arrived, true); err != nil {
		return nil, err
	}
	installed, err := s.Installed()
	for _, id := range ids {
		if !installed[id] {
			failed = append(failed, id)
		}
	}
	return failed, err
}

// switchOff waits for unqueued extensions to go, and switches off the rest.
func switchOff(s Session, u Undo) (failed []string, err error) {
	gone, err := waitFor(s, u.Queued, func(installed map[string]bool, id string) bool {
		_, ok := installed[id]
		return !ok
	})
	if err != nil {
		return nil, err
	}
	installed, err := s.Installed()
	if err != nil {
		return nil, err
	}
	var off []string
	for _, id := range u.SwitchedOn {
		if installed[id] {
			off = append(off, id)
		}
	}
	if err := s.SetEnabled(off, false); err != nil {
		return nil, err
	}
	installed, err = s.Installed()
	for _, id := range u.Queued {
		if !slices.Contains(gone, id) {
			failed = append(failed, id)
		}
	}
	for _, id := range u.SwitchedOn {
		if installed[id] {
			failed = append(failed, id)
		}
	}
	return failed, err
}

// waitFor returns the ids that are done, once they all are or nothing has changed for a while.
func waitFor(s Session, ids []string, done func(installed map[string]bool, id string) bool) (finished []string, err error) {
	for last := time.Now(); ; time.Sleep(500 * time.Millisecond) {
		installed, err := s.Installed()
		if err != nil {
			return nil, err
		}
		var now []string
		for _, id := range ids {
			if done(installed, id) {
				now = append(now, id)
			}
		}
		if len(now) != len(finished) {
			last = time.Now()
		}
		finished = now
		if len(finished) == len(ids) || time.Since(last) > installWait {
			return finished, nil
		}
	}
}

// loadState reads state from a snapshot, refusing any path that isn't part of that extension's state.
func loadState(f Family, file string, ids []string) (extensionState, error) {
	_, state, err := openSnapshot(file, ids)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", file, err)
	}
	for id, files := range state {
		for path := range files {
			if !safePath(f, id, path) {
				return nil, fmt.Errorf("%s has a file in an unexpected place, so it may have been tampered with: %q", file, path)
			}
		}
	}
	return state, nil
}

// safePath also refuses paths that aren't in their simplest form, such as "<extension>/../../Cookies".
func safePath(f Family, id, path string) bool {
	return filepath.IsLocal(path) && filepath.Clean(path) == path && f.OwnsPath(id, path)
}

func replaceState(f Family, p Profile, ids []string, state extensionState) error {
	root, err := os.OpenRoot(p.Dir) // can't write outside the profile, even through links
	if err != nil {
		return err
	}
	defer root.Close()
	for _, id := range ids {
		old, err := f.StatePaths(p, id)
		if err != nil {
			return err
		}
		for _, path := range old {
			if err := root.RemoveAll(path); err != nil {
				return err
			}
		}
		for path, data := range state[id] {
			if err := root.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return err
			}
			if err := root.WriteFile(path, data, 0o600); err != nil {
				return err
			}
		}
	}
	return nil
}

func chooseSnapshot(args []string, dir string, in *bufio.Reader, out io.Writer) (file string, err error) {
	if len(args) > 0 {
		file := filepath.Join(dir, strings.TrimSuffix(args[0], snapshotSuffix)+snapshotSuffix)
		if !exists(file) {
			return "", fmt.Errorf("no snapshot called %q in %s", args[0], dir)
		}
		return file, nil
	}
	files, err := snapshotFiles(dir)
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "", fmt.Errorf("no snapshots in %s. Make one with \"brosa save\"", dir)
	}
	for i, file := range files {
		fmt.Fprintf(out, "%2d  %s\n", i+1, strings.TrimSuffix(filepath.Base(file), snapshotSuffix))
	}
	n, err := chooseNumber("Snapshot", len(files), in, out)
	if err != nil {
		return "", err
	}
	return files[n], nil
}

// chooseExtensions is the only approval the user gives, so nothing outside its result may be switched on.
func chooseExtensions(snap *Snapshot, in *bufio.Reader, out io.Writer) ([]Extension, error) {
	var exts []Extension
	var ticked []bool
	var noStore []string
	for _, e := range snap.Extensions {
		if e.Store == "" {
			noStore = append(noStore, e.Name)
			continue
		}
		exts = append(exts, e)
		ticked = append(ticked, e.Enabled)
	}
	if len(noStore) > 0 {
		fmt.Fprintf(out, "Not from a store, so you'd need to reinstall these yourself: %s\n", strings.Join(noStore, ", "))
	}
	for {
		for i, e := range exts {
			box := "[ ]"
			if ticked[i] {
				box = "[x]"
			}
			note := ""
			if e.State == stateSkipped {
				note = "  (without its data)"
			}
			fmt.Fprintf(out, "%3d %s %s%s\n", i+1, box, e.Name, note)
		}
		fmt.Fprint(out, "\nThe ticked extensions will be installed and switched on, and their data replaced.\nPress Enter to continue, or type numbers to change them (such as 2 5-8), all or none: ")
		line, err := in.ReadString('\n')
		if err != nil {
			return nil, errors.New("stopped, so nothing was changed")
		}
		if strings.TrimSpace(line) == "" {
			break
		}
		if err := toggle(ticked, line); err != nil {
			fmt.Fprintf(out, "%v\n\n", err)
		}
	}
	var chosen []Extension
	for i, e := range exts {
		if ticked[i] {
			chosen = append(chosen, e)
		}
	}
	return chosen, nil
}

// toggle changes ticks from input such as "2 5-8", "all" or "none". It changes nothing if any part is wrong.
func toggle(ticked []bool, input string) error {
	next := slices.Clone(ticked)
	for _, word := range strings.Fields(strings.ReplaceAll(input, ",", " ")) {
		if word == "all" || word == "none" {
			for i := range next {
				next[i] = word == "all"
			}
			continue
		}
		first, last, isRange := strings.Cut(word, "-")
		if !isRange {
			last = first
		}
		a, errA := strconv.Atoi(first)
		b, errB := strconv.Atoi(last)
		if errA != nil || errB != nil || a < 1 || b > len(next) || a > b {
			return fmt.Errorf("%q isn't a number or range from 1 to %d", word, len(next))
		}
		for i := a - 1; i < b; i++ {
			next[i] = !next[i]
		}
	}
	copy(ticked, next)
	return nil
}

func snapshotFiles(dir string) ([]string, error) {
	return filepath.Glob(filepath.Join(dir, "*"+snapshotSuffix))
}
