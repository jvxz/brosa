package main

// Family is everything brosa needs to know about one browser family.
// See docs/adr/0003-browser-families-behind-one-interface.md.
type Family interface {
	Name() string
	// Profiles also returns the browsers it found but wasn't allowed to read.
	Profiles() (profiles []Profile, blocked []string, err error)
	Extensions(Profile) ([]Extension, error)
	// StatePaths returns the files and folders holding an extension's state, relative to Profile.Dir.
	StatePaths(p Profile, id string) ([]string, error)
	// OwnsPath reports whether a path belongs to an extension's state. Snapshots can come from anywhere.
	OwnsPath(id, path string) bool
	Running(Profile) bool

	// CanInstall explains why extensions can't be installed in this browser, or returns nil.
	CanInstall(Profile) error
	// Queued reports whether the browser has already been told to fetch an extension, for any profile.
	Queued(p Profile, id string) bool
	// Queue tells the browser to fetch extensions when it next starts.
	Queue(p Profile, ids []string) error
	// Unqueue makes the browser remove queued extensions when it next starts.
	Unqueue(p Profile, ids []string) error
	Start(Profile) (Session, error)
}

// Session is a running browser that brosa controls.
type Session interface {
	Installed() (enabled map[string]bool, err error)
	SetEnabled(ids []string, on bool) error
	Close() error
}

type Profile struct {
	Browser string // "helium"
	Name    string // "profile-1"
	Label   string // the name shown in the browser
	Dir     string
	DataDir string // the browser's folder, shared by all its profiles
}

func (p Profile) ID() string { return p.Browser + "/" + p.Name }

type Extension struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version string `json:"version"`
	Enabled bool   `json:"enabled"`
	Store   string `json:"store,omitempty"` // empty if it didn't come from a store
	State   string `json:"state"`
	Theme   bool   `json:"theme,omitempty"` // a browser only has one switched on
}

// Values of Extension.State.
const (
	stateSaved   = "saved"
	stateNone    = "none"    // the extension has stored nothing
	stateSkipped = "skipped" // left out on purpose
)
