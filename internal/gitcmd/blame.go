package gitcmd

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// BlameLine is one source line's blame annotation.
type BlameLine struct {
	SHA    string
	Author string
	When   time.Time
	Line   int
	Text   string
}

// Blame annotates a file at HEAD: `blame --line-porcelain` gives a
// fixed field set per line — cheap to parse, porcelain-stable.
func (c *Client) Blame(ctx context.Context, path string) ([]BlameLine, error) {
	out, err := c.Query(ctx, "blame", "--line-porcelain", "--", path)
	if err != nil {
		return nil, err
	}
	return ParseBlame(out), nil
}

// ParseBlame reads the line-porcelain stream: header lines per record
// then the source line prefixed by a tab.
func ParseBlame(out []byte) []BlameLine {
	var ls []BlameLine
	var cur *BlameLine
	flush := func() {
		if cur != nil {
			ls = append(ls, *cur)
			cur = nil
		}
	}
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "\t") {
			if cur != nil {
				cur.Text = l[1:]
				flush()
			}
			continue
		}
		f := strings.SplitN(l, " ", 2)
		switch f[0] {
		case "author":
			if cur == nil {
				cur = &BlameLine{}
			}
			cur.Author = f[1]
		case "author-time":
			if cur != nil {
				if ts, err := strconv.ParseInt(f[1], 10, 64); err == nil {
					cur.When = time.Unix(ts, 0)
				}
			}
		case "lineno":
			if cur != nil {
				cur.Line, _ = strconv.Atoi(f[1])
			}
		default:
			// a 40-hex record header starts a new entry
			if len(f[0]) >= 8 && cur == nil {
				cur = &BlameLine{SHA: f[0]}
			}
		}
	}
	flush()
	return ls
}

// Reword amends HEAD's message — IDEA's "Edit Commit Message" for the
// tip commit.
func (c *Client) Reword(ctx context.Context, msg string) (string, error) {
	return c.Op(ctx, []byte(msg), "commit", "--amend", "-F", "-")
}

// SquashIntoParent folds HEAD into its parent: soft reset then amend —
// the non-interactive part of rebase -i's squash.
func (c *Client) SquashIntoParent(ctx context.Context, msg string) (string, error) {
	if _, err := c.Op(ctx, nil, "reset", "--soft", "HEAD~1"); err != nil {
		return "", err
	}
	return c.Op(ctx, []byte(msg), "commit", "--amend", "-F", "-")
}

// DropCommit removes a commit from history via rebase --onto —
// non-interactive as long as nothing mid-sequence conflicts.
func (c *Client) DropCommit(ctx context.Context, sha string) (string, error) {
	return c.Op(ctx, nil, "rebase", "--onto", sha+"^", sha)
}
