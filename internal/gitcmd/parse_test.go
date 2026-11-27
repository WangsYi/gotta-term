package gitcmd

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestParseStatusV2(t *testing.T) {
	out := "# branch.oid 0123456789abcdef0123456789abcdef01234567\x00" +
		"# branch.head main\x00" +
		"# branch.upstream origin/main\x00" +
		"# branch.ab +2 -1\x00" +
		"1 M. N... 100644 100644 100644 abc def staged.go\x00" +
		"1 .M N... 100644 100644 100644 abc def dirty.go\x00" +
		"1 MM N... 100644 100644 100644 abc def both.go\x00" +
		"2 R. N... 100644 100644 100644 abc def R100 new.go\x00old.go\x00" +
		"1 A. N... 000000 100644 100644 000 def added.go\x00" +
		"1 .D N... 100644 000000 000000 abc def gone.go\x00" +
		"u UU N... 100644 100644 100644 100644 abc def ghi conf.go\x00" +
		"? scratch.txt\x00" +
		"! build.bin\x00"
	st := ParseStatusV2([]byte(out))
	if st.Branch != "main" || st.Upstream != "origin/main" {
		t.Fatalf("branch fields: %+v", st)
	}
	if st.Ahead != 2 || st.Behind != 1 {
		t.Fatalf("ab: %+v", st)
	}
	if st.OID[:8] != "01234567" {
		t.Fatalf("oid %q", st.OID)
	}
	if len(st.Changes) != 9 {
		t.Fatalf("changes %d: %+v", len(st.Changes), st.Changes)
	}
	byPath := map[string]Change{}
	for _, ch := range st.Changes {
		byPath[ch.Path] = ch
	}
	if !byPath["staged.go"].Staged() || byPath["staged.go"].Unstaged() {
		t.Fatal("M. classification")
	}
	if byPath["dirty.go"].Staged() || !byPath["dirty.go"].Unstaged() {
		t.Fatal(".M classification")
	}
	if !byPath["both.go"].Staged() || !byPath["both.go"].Unstaged() {
		t.Fatal("MM in both groups")
	}
	if byPath["new.go"].Orig != "old.go" {
		t.Fatalf("rename orig %q", byPath["new.go"].Orig)
	}
	if !byPath["conf.go"].Unmerged() {
		t.Fatalf("UU unmerged: %+v", byPath["conf.go"])
	}
	if !byPath["scratch.txt"].Untracked() || !byPath["build.bin"].Ignored() {
		t.Fatal("?/! records")
	}
}

func TestParseStatusV2Detached(t *testing.T) {
	out := "# branch.oid aaaa\x00# branch.head (detached)\x001 M. N... 1 1 1 a b f.go\x00"
	st := ParseStatusV2([]byte(out))
	if !st.Detached || st.Branch != "" {
		t.Fatalf("detached: %+v", st)
	}
}

func TestParseLog(t *testing.T) {
	out := "\x1eaaaabbbbcccc\x1faaaabbb\x1fAlice\x1f2026-10-30 10:00\x1fHEAD -> main, tag: v1, origin/main\x1fparent1\x1fAdd thing" +
		"\x1edddd\x1fdddd111\x1fBob\x1f2026-10-29 09:00\x1f\x1fp1 p2\x1fMerge branch"
	cms := ParseLog([]byte(out))
	if len(cms) != 2 {
		t.Fatalf("commits %d", len(cms))
	}
	if cms[0].Short != "aaaabbb" || cms[0].Subject != "Add thing" {
		t.Fatalf("%+v", cms[0])
	}
	if len(cms[0].Refs) != 3 || cms[0].Refs[1] != "tag: v1" {
		t.Fatalf("refs %+v", cms[0].Refs)
	}
	if len(cms[1].Parents) != 2 {
		t.Fatal("merge parents")
	}
}

func TestParseRefs(t *testing.T) {
	out := "refs/heads/main\tmain\torigin/main\t[ahead 1]\tabc1234\t*\n" +
		"refs/heads/feat\tfeat\t\t\tdef5678\t\n" +
		"refs/remotes/origin/main\torigin/main\t\t\tabc1234\t\n" +
		"refs/remotes/origin/HEAD\torigin/HEAD\t\t\tabc1234\t\n"
	brs := ParseRefs([]byte(out))
	if len(brs) != 3 {
		t.Fatalf("branches %d: %+v", len(brs), brs)
	}
	if !brs[0].Current || brs[0].Upstream != "origin/main" {
		t.Fatalf("current %+v", brs[0])
	}
	if !brs[2].Remote {
		t.Fatal("remote flag")
	}
}

func TestParseStashes(t *testing.T) {
	out := "stash@{0}\tWIP on main: abc stuff\nstash@{1}\tOn main: more\n"
	ss := ParseStashes([]byte(out))
	if len(ss) != 2 || ss[0].Ref != "stash@{0}" {
		t.Fatalf("%+v", ss)
	}
}

func TestParseNameStatus(t *testing.T) {
	out := "M\tmain.go\nA\tnew.go\nD\tgone.go\nR100\toldname.go\tnewname.go\n"
	fs := ParseNameStatus([]byte(out))
	if len(fs) != 4 {
		t.Fatalf("%+v", fs)
	}
	if fs[3].Orig != "oldname.go" || fs[3].Path != "newname.go" {
		t.Fatalf("rename %+v", fs[3])
	}
}

// --- runner script/argv builders ---------------------------------------------

func TestShScript(t *testing.T) {
	got := shScript("/repo dir", []string{"status", "--porcelain=v2", "-z"})
	want := `cd -- '/repo dir' && GIT_OPTIONAL_LOCKS=0 git 'status' '--porcelain=v2' '-z'`
	if got != want {
		t.Fatalf("%q != %q", got, want)
	}
	got = shScript("", []string{"commit", "-F", "-"})
	want = `cd && GIT_OPTIONAL_LOCKS=0 git 'commit' '-F' '-'`
	if got != want {
		t.Fatalf("%q", got)
	}
	// a path with a quote can't inject
	got = shScript("/a'b", []string{"log"})
	want = `cd -- '/a'\''b' && GIT_OPTIONAL_LOCKS=0 git 'log'`
	if got != want {
		t.Fatalf("%q", got)
	}
}

// fakeRun records argv and answers from a script keyed on args[0].
type fakeRun struct {
	calls [][]string
	out   map[string][]byte
	err   map[string]error
}

func (f *fakeRun) run(ctx context.Context, args []string, stdin []byte) ([]byte, error) {
	f.calls = append(f.calls, args)
	key := args[0]
	if len(args) > 1 {
		key = args[0] + " " + args[1]
	}
	if e := f.err[key]; e != nil {
		return nil, e
	}
	if o, ok := f.out[key]; ok {
		return o, nil
	}
	if o, ok := f.out[args[0]]; ok {
		return o, nil
	}
	return nil, nil
}

func TestClientOpArgv(t *testing.T) {
	fr := &fakeRun{}
	c := New("/repo", "", false, fr.run)
	ctx := context.Background()
	_, _ = c.Stage(ctx, "a.go", "b dir/c.go")
	_, _ = c.Commit(ctx, "msg\nline2", false)
	_, _ = c.Push(ctx, true)
	if got := fr.calls[0]; !reflect.DeepEqual(got, []string{"add", "--", "a.go", "b dir/c.go"}) {
		t.Fatalf("stage %v", got)
	}
	if got := fr.calls[1]; !reflect.DeepEqual(got, []string{"commit", "-F", "-"}) {
		t.Fatalf("commit %v", got)
	}
	if got := fr.calls[2]; !reflect.DeepEqual(got, []string{"push", "-u", "origin", "HEAD"}) {
		t.Fatalf("push -u %v", got)
	}
}

func TestErrorClassify(t *testing.T) {
	e := &Error{Err: errors.New("exit status 128"), Stderr: "fatal: not a git repository (or any of the parent directories)"}
	if !e.NotRepo() || e.Missing() {
		t.Fatal("notrepo classify")
	}
	e = &Error{Err: errors.New("exit status 127"), Stderr: "sh: git: command not found"}
	if !e.Missing() {
		t.Fatal("missing classify")
	}
	e = &Error{Err: errors.New("exit status 128"), Stderr: "fatal: your current branch 'main' does not have any commits yet"}
	if !e.Unborn() {
		t.Fatal("unborn classify")
	}
}

// The ssh channel folds the remote's stderr into the error's text. The
// panel must still read git's own words: a folder outside a repository
// is the friendly not-repo state, not a raw "exit status 128" line.
func TestSSHErrorsCarryGitsWords(t *testing.T) {
	e := wrapSSH(errors.New("exit status 128: fatal: not a git repository (or any parent up to mount point /)\nStopping at filesystem boundary (GIT_DISCOVERY_ACROSS_FILESYSTEM not set)."), []string{"rev-parse", "--show-toplevel"})
	if !e.(*Error).NotRepo() {
		t.Fatalf("the folded ssh error is not recognised as a non-repo: %v", e)
	}
	if strings.HasPrefix(e.Error(), "exit status") {
		t.Fatalf("the exit line reached the UI: %q", e.Error())
	}

	e = wrapSSH(errors.New("exit status 255: ssh: connect to host box port 22: Connection refused"), nil)
	if e.(*Error).NotRepo() || e.(*Error).Missing() {
		t.Fatalf("a transport failure was read as git's own: %v", e)
	}
}
