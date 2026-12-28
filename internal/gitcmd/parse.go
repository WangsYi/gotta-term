package gitcmd

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

// Change is one porcelain-v2 entry: X the staged column, Y the
// worktree one, both '.' for untouched. Orig is a rename's source.
type Change struct {
	Path string
	Orig string
	X, Y byte
}

// Staged reports the entry carries an index-side change.
func (c Change) Staged() bool { return stagedLetter(c.X) }

// Unstaged reports a worktree-side change (unmerged excluded).
func (c Change) Unstaged() bool { return !c.Unmerged() && worktreeLetter(c.Y) }

// Untracked/ignored are the '?'/'!' records.
func (c Change) Untracked() bool { return c.X == '?' }
func (c Change) Ignored() bool   { return c.X == '!' }

// Unmerged is a conflict — any U in either column.
func (c Change) Unmerged() bool { return c.X == 'U' || c.Y == 'U' || c.X == 'A' && c.Y == 'A' || c.X == 'D' && c.Y == 'D' }

// Letter is the one-character badge the panel shows.
func (c Change) Letter() byte {
	switch {
	case c.Unmerged():
		return 'U'
	case c.Untracked():
		return '?'
	case c.Staged() && c.Unstaged():
		return 'M' // both sides touched: shows in both groups anyway
	case c.Staged():
		return c.X
	}
	return c.Y
}

func stagedLetter(x byte) bool {
	switch x {
	case 'M', 'A', 'D', 'R', 'C', 'T':
		return true
	}
	return false
}

func worktreeLetter(y byte) bool {
	switch y {
	case 'M', 'D', 'T':
		return true
	}
	return false
}

// Status is the parsed `status --porcelain=v2 --branch -z` output.
type Status struct {
	OID      string
	Branch   string // "(detached)" when head is a raw oid
	Upstream string
	Ahead    int
	Behind   int
	Merging  bool
	Detached bool
	Changes  []Change
}

// ParseStatusV2 decodes the -z stream: NUL-terminated records, header
// lines starting '#'. Renames (kind 2) consume a second record — the
// source path — per the -z layout.
func ParseStatusV2(out []byte) *Status {
	st := &Status{}
	recs := strings.Split(string(out), "\x00")
	for i := 0; i < len(recs); i++ {
		r := recs[i]
		if r == "" {
			continue
		}
		if r[0] == '#' {
			st.header(r)
			continue
		}
		switch r[0] {
		case '1', 'u':
			ch := v2Change(r)
			st.Changes = append(st.Changes, ch)
		case '2':
			ch := v2Change(r)
			if i+1 < len(recs) {
				i++
				ch.Orig = recs[i]
			}
			st.Changes = append(st.Changes, ch)
		case '?', '!':
			st.Changes = append(st.Changes, Change{Path: r[2:], X: r[0], Y: '.'})
		}
	}
	return st
}

func (st *Status) header(r string) {
	f := strings.Fields(r)
	if len(f) < 2 {
		return
	}
	switch f[1] {
	case "branch.oid":
		if len(f) >= 3 && f[2] != "(initial)" {
			st.OID = f[2]
		}
	case "branch.head":
		if len(f) >= 3 {
			if f[2] == "(detached)" {
				st.Detached = true
			} else {
				st.Branch = f[2]
			}
		}
	case "branch.upstream":
		if len(f) >= 3 {
			st.Upstream = f[2]
		}
	case "branch.ab":
		if len(f) >= 4 {
			st.Ahead, _ = strconv.Atoi(strings.TrimPrefix(f[2], "+"))
			st.Behind, _ = strconv.Atoi(strings.TrimPrefix(f[3], "-"))
		}
	}
}

// v2Change reads the space-separated fields of a kind-1/2/u record:
// "1 XY sub mH mI mW hH hI path" (kind 2 adds an Xscore field before
// path; u carries three blob hashes). The path index differs per kind
// and paths may contain spaces, so the tail is taken whole.
func v2Change(r string) Change {
	ch := Change{}
	if len(r) < 4 {
		return ch
	}
	ch.X, ch.Y = r[2], r[3]
	fields := 8 // kind 1: path is the 9th token
	switch r[0] {
	case '2':
		fields = 9 // the Xscore column
	case 'u':
		fields = 10 // m1 m2 m3 h1 h2 h3
	}
	parts := strings.SplitN(r, " ", fields+1)
	ch.Path = parts[len(parts)-1]
	return ch
}

// Commit is one `log` row.
type Commit struct {
	SHA, Short string
	Author     string
	When       string
	Subject    string
	Refs       []string // decorations: branch/tag names, "HEAD -> x" kept
	Parents    []string // parent SHAs, for the log's lane layout
}

// ParseLog decodes the record stream Log asks for: \x1e between
// commits, \x1f between fields.
func ParseLog(out []byte) []Commit {
	var commits []Commit
	for _, rec := range strings.Split(string(out), "\x1e") {
		f := strings.Split(strings.Trim(rec, "\n\x1e"), "\x1f")
		if len(f) < 7 || f[0] == "" {
			continue
		}
		cm := Commit{SHA: f[0], Short: f[1], Author: f[2], When: f[3], Subject: f[6]}
		for _, d := range strings.Split(f[4], ", ") {
			if d = strings.TrimSpace(d); d != "" {
				cm.Refs = append(cm.Refs, d)
			}
		}
		if f[5] != "" {
			cm.Parents = strings.Fields(f[5])
		}
		commits = append(commits, cm)
	}
	return commits
}

// Branch is one ref from for-each-ref.
type Branch struct {
	Name     string // short name
	Remote   bool   // refs/remotes/*
	Current  bool
	Upstream string
	Track    string // "[ahead 1]", "[behind 2]", "[gone]", ""
}

// ParseRefs decodes the %09-separated for-each-ref rows.
func ParseRefs(out []byte) []Branch {
	var brs []Branch
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(line, "\x09")
		if len(f) < 6 {
			continue
		}
		b := Branch{Name: f[1], Upstream: f[2], Track: f[3], Current: f[5] == "*"}
		switch {
		case strings.HasPrefix(f[0], "refs/heads/"):
		case strings.HasPrefix(f[0], "refs/remotes/"):
			b.Remote = true
			if strings.HasSuffix(b.Name, "/HEAD") {
				continue // the remote's symref isn't checkout-able
			}
		default:
			continue
		}
		brs = append(brs, b)
	}
	return brs
}

// Stash is one `stash list` row.
type Stash struct {
	Ref string // stash@{n}
	Msg string
}

func ParseStashes(out []byte) []Stash {
	var ss []Stash
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.SplitN(line, "\x09", 2)
		if len(f) != 2 || f[0] == "" {
			continue
		}
		ss = append(ss, Stash{Ref: f[0], Msg: f[1]})
	}
	return ss
}

// CommitFile is one --name-status entry of `git show`.
type CommitFile struct {
	Status byte // M A D R C T
	Path   string
	Orig   string // rename source
}

// ParseNameStatus reads `show --name-status` lines ("M\tpath",
// "R100\tnew\told").
func ParseNameStatus(out []byte) []CommitFile {
	var fs []CommitFile
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 2 || f[0] == "" {
			continue
		}
		cf := CommitFile{Status: f[0][0], Path: f[1]}
		if len(f) > 2 {
			cf.Orig, cf.Path = f[1], f[2]
		}
		fs = append(fs, cf)
	}
	return fs
}

// --- commands the parsers pair with -----------------------------------------

// CurrentBranch returns the active branch name (or short commit SHA on a
// detached HEAD). Returns "" without error when the directory is not a git repo.
func (c *Client) CurrentBranch(ctx context.Context) (string, error) {
	out, err := c.Query(ctx, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", err
	}
	br := strings.TrimSpace(string(out))
	if br == "HEAD" {
		if sha, serr := c.Query(ctx, "rev-parse", "--short", "HEAD"); serr == nil {
			if s := strings.TrimSpace(string(sha)); s != "" {
				return s, nil
			}
		}
	}
	return br, nil
}

// Status refreshes the change list; a merge probe tags along only when
// conflicts show.
func (c *Client) Status(ctx context.Context) (*Status, error) {
	out, err := c.Query(ctx, "status", "--porcelain=v2", "--branch", "--untracked-files=all", "-z")
	if err != nil {
		return nil, err
	}
	st := ParseStatusV2(out)
	for _, ch := range st.Changes {
		if ch.Unmerged() {
			st.Merging = true
			break
		}
	}
	return st, nil
}

// Log lists n commits of HEAD (nil, nil on an unborn branch).
func (c *Client) Log(ctx context.Context, n int) ([]Commit, error) {
	return c.LogRef(ctx, "", n)
}

// LogRef scopes the log to one ref ("master", "origin/x"); "" is
// --all — the GitLens-style every-branch view.
func (c *Client) LogRef(ctx context.Context, ref string, n int) ([]Commit, error) {
	args := []string{"log"}
	if ref == "" {
		args = append(args, "--all")
	} else {
		args = append(args, ref)
	}
	out, err := c.Query(ctx, append(args,
		"--pretty=format:%x1e%H%x1f%h%x1f%an%x1f%ad%x1f%D%x1f%P%x1f%s",
		"--date=format:%Y-%m-%d %H:%M", "-n", strconv.Itoa(n))...)
	if err != nil {
		var ee *Error
		if errors.As(err, &ee) && ee.Unborn() {
			return nil, nil
		}
		return nil, err
	}
	return ParseLog(out), nil
}

// Branches lists local and remote refs, newest commit first.
func (c *Client) Branches(ctx context.Context) ([]Branch, error) {
	out, err := c.Query(ctx, "for-each-ref", "refs/heads", "refs/remotes",
		"--sort=-committerdate",
		"--format=%(refname)%09%(refname:short)%09%(upstream:short)%09%(upstream:track)%09%(objectname:short)%09%(HEAD)")
	if err != nil {
		return nil, err
	}
	return ParseRefs(out), nil
}

// Stashes lists the stash stack, top first.
func (c *Client) Stashes(ctx context.Context) ([]Stash, error) {
	out, err := c.Query(ctx, "stash", "list", "--format=%gd%x09%gs")
	if err != nil {
		return nil, err
	}
	return ParseStashes(out), nil
}

// CommitFiles lists what sha touched.
func (c *Client) CommitFiles(ctx context.Context, sha string) ([]CommitFile, error) {
	out, err := c.Query(ctx, "show", "--format=", "--name-status", sha)
	if err != nil {
		return nil, err
	}
	return ParseNameStatus(out), nil
}

// ShowBlob reads the file's text at rev ("HEAD:x", ":x" for the index,
// "<sha>:x"); nil, nil when the path doesn't exist in that rev.
func (c *Client) ShowBlob(ctx context.Context, revPath string) ([]byte, error) {
	out, err := c.Query(ctx, "show", revPath)
	if err != nil {
		var ee *Error
		if errors.As(err, &ee) {
			s := ee.Stderr
			if ee.Unborn() || strings.Contains(s, "does not exist") ||
				strings.Contains(s, "exists on disk") || strings.Contains(s, "bad revision") {
				return nil, nil
			}
		}
		return nil, err
	}
	return out, nil
}
