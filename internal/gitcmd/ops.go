package gitcmd

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

// The mutation surface the git panel drives. Every call is one git
// invocation returning its stdout for the output strip ("" when git
// stayed quiet); errors carry stderr for display.

func (c *Client) Stage(ctx context.Context, paths ...string) (string, error) {
	return c.Op(ctx, nil, append([]string{"add", "--"}, paths...)...)
}

func (c *Client) Unstage(ctx context.Context, paths ...string) (string, error) {
	// reset (no HEAD arg) works on unborn branches too.
	return c.Op(ctx, nil, append([]string{"reset", "-q", "--"}, paths...)...)
}

func (c *Client) StageAll(ctx context.Context) (string, error) {
	return c.Op(ctx, nil, "add", "-A")
}

func (c *Client) UnstageAll(ctx context.Context) (string, error) {
	return c.Op(ctx, nil, "reset", "-q")
}

// Discard restores tracked worktree files from the index/HEAD.
func (c *Client) Discard(ctx context.Context, paths ...string) (string, error) {
	return c.Op(ctx, nil, append([]string{"checkout", "--"}, paths...)...)
}

// Clean removes untracked paths (files or dirs; -d only when a path
// names a directory — callers pass clean args ready-made).
func (c *Client) Clean(ctx context.Context, paths ...string) (string, error) {
	return c.Op(ctx, nil, append([]string{"clean", "-fd", "--"}, paths...)...)
}

// Commit commits the staged set; amend rewrites HEAD; message rides
// stdin (-F -) so quoting and newlines are never an argv problem.
func (c *Client) Commit(ctx context.Context, msg string, amend bool) (string, error) {
	args := []string{"commit", "-F", "-"}
	if amend {
		args = append(args, "--amend")
	}
	return c.Op(ctx, []byte(msg), args...)
}

func (c *Client) Fetch(ctx context.Context) (string, error) {
	return c.Op(ctx, nil, "fetch", "--all", "--prune")
}

// Pull runs the repo's configured reconciliation; rebase/ffOnly pin it.
func (c *Client) Pull(ctx context.Context, rebase, ffOnly bool) (string, error) {
	args := []string{"pull"}
	switch {
	case rebase:
		args = append(args, "--rebase")
	case ffOnly:
		args = append(args, "--ff-only")
	}
	return c.Op(ctx, nil, args...)
}

// Push pushes HEAD; setUpstream uses `-u origin HEAD` for a branch
// that has no upstream yet.
func (c *Client) Push(ctx context.Context, setUpstream bool) (string, error) {
	if setUpstream {
		return c.Op(ctx, nil, "push", "-u", "origin", "HEAD")
	}
	return c.Op(ctx, nil, "push")
}

func (c *Client) Switch(ctx context.Context, name string) (string, error) {
	return c.Op(ctx, nil, "switch", name)
}

// Track checks out a remote branch as a same-named local tracking it.
func (c *Client) Track(ctx context.Context, remote string) (string, error) {
	local := remote
	for i := 0; i < len(remote); i++ {
		if remote[i] == '/' {
			local = remote[i+1:]
			break
		}
	}
	return c.Op(ctx, nil, "switch", "-c", local, "--track", remote)
}

func (c *Client) NewBranch(ctx context.Context, name, at string) (string, error) {
	if at == "" {
		return c.Op(ctx, nil, "switch", "-c", name)
	}
	return c.Op(ctx, nil, "branch", name, at)
}

func (c *Client) RenameBranch(ctx context.Context, old, new string) (string, error) {
	return c.Op(ctx, nil, "branch", "-m", old, new)
}

func (c *Client) DeleteBranch(ctx context.Context, name string, force bool) (string, error) {
	flag := "-d"
	if force {
		flag = "-D"
	}
	return c.Op(ctx, nil, "branch", flag, name)
}

func (c *Client) DeleteRemoteBranch(ctx context.Context, remote, name string) (string, error) {
	return c.Op(ctx, nil, "push", remote, "--delete", name)
}

func (c *Client) Merge(ctx context.Context, name string) (string, error) {
	return c.Op(ctx, nil, "merge", name)
}

func (c *Client) Rebase(ctx context.Context, name string) (string, error) {
	return c.Op(ctx, nil, "rebase", name)
}

func (c *Client) Revert(ctx context.Context, sha string) (string, error) {
	return c.Op(ctx, nil, "revert", "--no-edit", sha)
}

func (c *Client) CherryPick(ctx context.Context, sha string) (string, error) {
	return c.Op(ctx, nil, "cherry-pick", sha)
}

// Reset moves HEAD to sha; mode is "--soft"|"--mixed"|"--hard".
func (c *Client) Reset(ctx context.Context, sha, mode string) (string, error) {
	return c.Op(ctx, nil, "reset", mode, sha)
}

// CheckoutSHA detaches HEAD at sha.
func (c *Client) CheckoutSHA(ctx context.Context, sha string) (string, error) {
	return c.Op(ctx, nil, "checkout", sha)
}

func (c *Client) Tag(ctx context.Context, name, sha string) (string, error) {
	return c.Op(ctx, nil, "tag", name, sha)
}

// ResolveConflict checks one side of a conflicted file out, then marks
// it resolved with add — ours/theirs as the merge columns name them.
func (c *Client) ResolveConflict(ctx context.Context, path, side string) (string, error) {
	if _, err := c.Op(ctx, nil, "checkout", "--"+side, "--", path); err != nil {
		return "", err
	}
	return c.Op(ctx, nil, "add", "--", path)
}

func (c *Client) MarkResolved(ctx context.Context, path string) (string, error) {
	return c.Op(ctx, nil, "add", "--", path)
}

// Abort backs out of whichever operation left conflicts: merge, rebase
// or cherry-pick, tried in order.
func (c *Client) Abort(ctx context.Context) (string, error) {
	for _, op := range [][2]string{{"merge", "--abort"}, {"rebase", "--abort"}, {"cherry-pick", "--abort"}} {
		if out, err := c.Op(ctx, nil, op[0], op[1]); err == nil {
			return out, nil
		}
	}
	return "", nil
}

// StashPush stashes tracked changes (-u adds untracked) with a message.
func (c *Client) StashPush(ctx context.Context, msg string, untracked bool) (string, error) {
	args := []string{"stash", "push", "-m", msg}
	if untracked {
		args = append(args, "-u")
	}
	return c.Op(ctx, nil, args...)
}

func (c *Client) StashApply(ctx context.Context, ref string) (string, error) {
	return c.Op(ctx, nil, "stash", "apply", ref)
}
func (c *Client) StashPop(ctx context.Context, ref string) (string, error) {
	return c.Op(ctx, nil, "stash", "pop", ref)
}
func (c *Client) StashDrop(ctx context.Context, ref string) (string, error) {
	return c.Op(ctx, nil, "stash", "drop", ref)
}

func (c *Client) Init(ctx context.Context) (string, error) {
	return c.Op(ctx, nil, "init")
}

// CommitOnly commits only the listed paths' worktree changes
// (git's -o/--only): the changelist-style "commit checked files".
func (c *Client) CommitOnly(ctx context.Context, msg string, paths ...string) (string, error) {
	args := append([]string{"commit", "-o", "-F", "-", "--"}, paths...)
	return c.Op(ctx, []byte(msg), args...)
}

// RebaseTodo lists the last n commits oldest-first — the editable
// list for the panel's rebase view.
func (c *Client) RebaseTodo(ctx context.Context, n int) ([]TodoItem, error) {
	out, err := c.Query(ctx, "log", "--reverse", "--format=%H%x09%h%x09%s", "-n", strconv.Itoa(n))
	if err != nil {
		var ee *Error
		if errors.As(err, &ee) && ee.Unborn() {
			return nil, nil
		}
		return nil, err
	}
	var items []TodoItem
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.SplitN(line, "\x09", 3)
		if len(f) == 3 {
			items = append(items, TodoItem{Action: "pick", SHA: f[0], Short: f[1], Subject: f[2]})
		}
	}
	return items, nil
}

// TodoItem is one line of a rebase todo script.
type TodoItem struct {
	Action  string // pick|reword|edit|squash|fixup|drop
	SHA     string
	Short   string
	Subject string
	Message string // reword's message
}

// RebaseInteractive runs `git rebase -i HEAD~n` with the prepared
// todo: seqEditor is the GIT_SEQUENCE_EDITOR command that installs
// our script (see the panel's writer). Onto keeps the base for
// rebase --onto semantics when non-empty.
func (c *Client) RebaseInteractive(ctx context.Context, seqEditor string, n int) (string, error) {
	return c.Op(ctx, nil, "-c", "sequence.editor="+seqEditor, "rebase", "-i", "HEAD~"+strconv.Itoa(n))
}

// PushBranch publishes a local branch: `git push -u origin <name>`.
func (c *Client) PushBranch(ctx context.Context, name string) (string, error) {
	return c.Op(ctx, nil, "push", "-u", "origin", name)
}
