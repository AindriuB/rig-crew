// Package plan declares what an adapter renders and the install engine
// applies. It holds types only; nothing in it touches the disk.
package plan

// Scope is where an install lands: the user's home or one project.
type Scope struct {
	Global bool
	Base   string // absolute: home, or the project directory
	Home   string // absolute
}

// Name is "global" or "project".
func (s Scope) Name() string {
	if s.Global {
		return "global"
	}
	return "project"
}

// Plan is everything one role needs written for one harness in one scope.
type Plan struct {
	Harness  string
	Role     string
	Owner    string // v2: the manifest record key; set with StateDir
	StateDir string // v2: absolute directory holding manifest.json and lock; "" keeps the v1 layout
	Scope    Scope
	Root     string // absolute harness directory in the scope
	Files    []File
	// OwnDirs are absolute folders under Root that only this owner may have
	// made: one already there, with no file in the owner's record, is refused.
	OwnDirs  []string
	Merges   []JSONMerge
	Workflow *WorkflowFile
	Exports  []EnvVar
	Reports  []Report

	// Activation, when set, is recorded with the owner (v2 only).
	Activation *Activation
}

// Activation is what a plan switched on, and where.
type Activation struct {
	Harness  string
	Level    string // "global", "project" or "session"
	Profiles []string
	Packs    []string
}

// File is an owned file, written whole.
type File struct {
	Path string // absolute, under Root
	Data []byte
	// Executable asks for the execute bit, where the system has one.
	Executable bool
}

// JSONMerge adds entries to a shared JSON settings file.
type JSONMerge struct {
	Path   string  // absolute, under Root
	Append []Entry // array members
	Set    []Entry // object string values
}

// Entry addresses one value in a settings file.
type Entry struct {
	Key   []string // for example ["permissions","allow"] or ["env","RIG_ACTOR"]
	Value string
	// Raw, in a Set entry, is a JSON value (object, bool or string) set in
	// place of Value. Zero keeps the string behaviour.
	Raw []byte
}

// WorkflowFile is the workflow copied outside the scope and shared by scopes.
type WorkflowFile struct {
	Name string
	Path string // absolute
	Data []byte
}

// EnvVar is an export line for a harness with no environment setting.
type EnvVar struct {
	Name  string
	Value string
}

// Report is a harness limitation to show the user.
type Report struct {
	Code    string
	Message string
}
