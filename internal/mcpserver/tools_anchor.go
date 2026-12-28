package mcpserver

type anchorSetArgs struct {
	Commits  []string `json:"commits,omitempty" jsonschema:"commit anchors (sha or revision; resolved to full sha)"`
	Paths    []string `json:"paths,omitempty" jsonschema:"path anchors"`
	Dirs     []string `json:"dirs,omitempty" jsonschema:"directory anchors"`
	Branches []string `json:"branches,omitempty" jsonschema:"branch anchors"`
}

type anchorSetBranchlessArgs struct {
	Commits []string `json:"commits,omitempty" jsonschema:"commit anchors (sha or revision; resolved to full sha)"`
	Paths   []string `json:"paths,omitempty" jsonschema:"path anchors"`
	Dirs    []string `json:"dirs,omitempty" jsonschema:"directory anchors"`
}

type localityArgs struct {
	Local bool `json:"local,omitempty" jsonschema:"keep it on this clone: sync and git push never publish it"`
	Sync  bool `json:"sync,omitempty" jsonschema:"publish it even when a local default (label, attachment size or name) matches"`
}

func localityFlags(flags []string, a localityArgs) []string {
	flags = optBool(flags, "--local", a.Local)
	return optBool(flags, "--sync", a.Sync)
}

func anchorSetFlags(flags []string, a anchorSetArgs) []string {
	flags = optRepeated(flags, "--commit", a.Commits)
	flags = optRepeated(flags, "--path", a.Paths)
	flags = optRepeated(flags, "--dir", a.Dirs)
	flags = optRepeated(flags, "--branch", a.Branches)
	return flags
}

func anchorSetBranchlessFlags(flags []string, a anchorSetBranchlessArgs) []string {
	flags = optRepeated(flags, "--commit", a.Commits)
	flags = optRepeated(flags, "--path", a.Paths)
	flags = optRepeated(flags, "--dir", a.Dirs)
	return flags
}
