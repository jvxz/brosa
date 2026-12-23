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
	Running(Profile) bool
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
}

// Values of Extension.State.
const (
	stateSaved   = "saved"
	stateNone    = "none"    // the extension has stored nothing
	stateSkipped = "skipped" // left out on purpose
)
