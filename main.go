// Command brosa saves browser extensions and their data, and restores them in other browsers.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

const usage = `brosa saves browser extensions and their data, and restores them in other browsers.

  brosa save [profile]                 Save a snapshot, for example: brosa save arc/default
  brosa restore [snapshot] [profile]   Restore a snapshot into a profile
  brosa undo                           Reverse the last restore
  brosa list                           List snapshots

  --dir <folder>   Where snapshots are kept (default ~/.brosa)
  --force          Carry on without waiting for the browser to close
`

func main() {
	home, err := os.UserHomeDir()
	if err == nil {
		family := chromium{root: filepath.Join(home, "Library", "Application Support")}
		err = run(os.Args[1:], family, filepath.Join(home, ".brosa"), os.Stdin, os.Stdout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "brosa:", err)
		os.Exit(1)
	}
}

func run(args []string, family Family, defaultDir string, stdin io.Reader, out io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(out, usage)
		return nil
	}
	flags := flag.NewFlagSet("brosa", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dir := flags.String("dir", defaultDir, "")
	force := flags.Bool("force", false, "")

	// The flag package stops at the first argument that isn't a flag, so parse in rounds.
	var words []string
	for rest := args; len(rest) > 0; {
		if err := flags.Parse(rest); errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(out, usage)
			return nil
		} else if err != nil {
			return err
		}
		if rest = flags.Args(); len(rest) > 0 {
			words, rest = append(words, rest[0]), rest[1:]
		}
	}

	in := bufio.NewReader(stdin)
	if len(words) > 0 {
		switch command, args := words[0], words[1:]; {
		case command == "save" && len(args) <= 1:
			return save(family, args, *dir, *force, in, out)
		case command == "restore" && len(args) <= 2:
			return restore(family, args, *dir, *force, in, out)
		case command == "undo" && len(args) == 0:
			return undo(family, *dir, *force, out)
		case command == "list" && len(args) == 0:
			return list(*dir, out)
		}
	}
	return fmt.Errorf("unknown command %q\n\n%s", strings.Join(words, " "), usage)
}

func save(f Family, args []string, dir string, force bool, in *bufio.Reader, out io.Writer) error {
	p, err := chooseProfile(f, args, in, out)
	if err != nil {
		return err
	}
	open := waitForClose(f, p, force, "this snapshot may be incomplete", out)
	file, snap, err := saveSnapshot(f, p, dir, time.Now(), open, nil)
	if err != nil {
		return err
	}
	var skipped, noStore []string
	for _, e := range snap.Extensions {
		if e.State == stateSkipped {
			skipped = append(skipped, e.Name)
		}
		if e.Store == "" {
			noStore = append(noStore, e.Name)
		}
	}
	fmt.Fprintf(out, "Saved %d extensions from %s to %s (%s)\n", len(snap.Extensions), p.ID(), file, fileSize(file))
	if len(skipped) > 0 {
		fmt.Fprintf(out, "Password managers, listed without their data: %s\n", strings.Join(skipped, ", "))
	}
	if len(noStore) > 0 {
		fmt.Fprintf(out, "Not from a store, so you'd need to reinstall these yourself: %s\n", strings.Join(noStore, ", "))
	}
	return nil
}

// waitForClose returns once the browser is closed. With force it returns straight away, reporting whether it's open.
func waitForClose(f Family, p Profile, force bool, risk string, out io.Writer) (open bool) {
	if !f.Running(p) {
		return false
	}
	if force {
		fmt.Fprintf(out, "Warning: %s is open, so %s.\n", p.Browser, risk)
		return true
	}
	fmt.Fprintf(out, "Waiting for %s to close. Quit it to continue, or press Ctrl+C to stop.\n", p.Browser)
	for f.Running(p) {
		time.Sleep(time.Second)
	}
	return false
}

func chooseProfile(f Family, args []string, in *bufio.Reader, out io.Writer) (Profile, error) {
	profiles, blocked, err := f.Profiles()
	if err != nil {
		return Profile{}, err
	}
	warnBlocked := func() {
		if len(blocked) > 0 {
			fmt.Fprintf(out, "brosa isn't allowed to read: %s. Giving your terminal Full Disk Access may fix this (System Settings > Privacy & Security).\n", strings.Join(blocked, ", "))
		}
	}
	if len(profiles) == 0 {
		warnBlocked()
		return Profile{}, errors.New("no browser profiles with extensions found")
	}
	if len(args) > 0 {
		var ids []string
		for _, p := range profiles {
			if p.ID() == args[0] {
				return p, nil
			}
			ids = append(ids, p.ID())
		}
		warnBlocked()
		return Profile{}, fmt.Errorf("no profile called %q. Found: %s", args[0], strings.Join(ids, ", "))
	}

	warnBlocked()
	for i, p := range profiles {
		fmt.Fprintf(out, "%2d  %s  (%s)\n", i+1, p.ID(), p.Label)
	}
	n, err := chooseNumber("Profile", len(profiles), in, out)
	if err != nil {
		return Profile{}, err
	}
	return profiles[n], nil
}

func chooseNumber(what string, count int, in *bufio.Reader, out io.Writer) (index int, err error) {
	fmt.Fprintf(out, "%s number: ", what)
	line, _ := in.ReadString('\n')
	n, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || n < 1 || n > count {
		return 0, fmt.Errorf("choose a number from 1 to %d", count)
	}
	return n - 1, nil
}

func list(dir string, out io.Writer) error {
	files, err := snapshotFiles(dir)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		fmt.Fprintf(out, "No snapshots in %s\n", dir)
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 0, 3, ' ', 0)
	fmt.Fprintln(tw, "SNAPSHOT\tPROFILE\tSAVED\tEXTENSIONS\tSIZE\t")
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), snapshotSuffix)
		snap, err := readSnapshot(file)
		if err != nil {
			fmt.Fprintf(tw, "%s\tcan't be read: %v\t\t\t\t\n", name, err)
			continue
		}
		note := ""
		if snap.Undo != nil {
			note = "taken before a restore"
		}
		if snap.Incomplete {
			note = "may be incomplete"
		}
		fmt.Fprintf(tw, "%s\t%s/%s\t%s\t%d\t%s\t%s\n", name, snap.Browser, snap.Profile,
			snap.Created.Local().Format("2 Jan 2006 15:04"), len(snap.Extensions), fileSize(file), note)
	}
	return tw.Flush()
}

func fileSize(file string) string {
	info, err := os.Stat(file)
	if err != nil {
		return "?"
	}
	return fmt.Sprintf("%.1f MB", float64(info.Size())/1e6)
}
