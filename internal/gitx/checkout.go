package gitx

import (
	"bytes"
	"context"
	"fmt"
	"strings"
)

// Checkout is a single Git status observation. An unborn branch has a
// name and no Head, and a detached HEAD has a hash and no branch.
type Checkout struct {
	Branch  string
	Head    string
	Changes []Change
}

type Change struct {
	Path     string
	Code     string // Git's index/worktree XY, or ? for an untracked file
	Conflict bool
}

// InspectCheckout asks Git for names and status only. Turning off rename
// detection gives both sides of a rename their own path and exclusion check.
func InspectCheckout(ctx context.Context, root string) (Checkout, error) {
	cmd := gitCommandContext(ctx, root, "status", "--porcelain=v2", "-z", "--branch",
		"--no-ahead-behind", "--untracked-files=all", "--no-renames")
	data, overflow, err := boundedOutput(cmd, 4<<20)
	if err != nil {
		return Checkout{}, fmt.Errorf("reading Git status: %w", err)
	}
	if overflow {
		return Checkout{}, fmt.Errorf("output from Git status exceeds 4 MiB")
	}
	return parseCheckout(data)
}

func parseCheckout(data []byte) (Checkout, error) {
	var c Checkout
	var haveHead, haveBranch bool
	for raw := range bytes.SplitSeq(data, []byte{0}) {
		line := string(raw)
		switch {
		case line == "":
		case strings.HasPrefix(line, "# branch.oid "):
			value := strings.TrimPrefix(line, "# branch.oid ")
			haveHead = ValidSHA(value) || value == "(initial)"
			if ValidSHA(value) {
				c.Head = value
			}
		case strings.HasPrefix(line, "# branch.head "):
			value := strings.TrimPrefix(line, "# branch.head ")
			haveBranch = value != ""
			if value != "(detached)" {
				c.Branch = value
			}
		case strings.HasPrefix(line, "# "): // upstream and future optional headers
		case strings.HasPrefix(line, "? ") && len(line) > 2:
			c.Changes = append(c.Changes, Change{Path: line[2:], Code: "?"})
		case strings.HasPrefix(line, "1 "), strings.HasPrefix(line, "u "):
			fields := 9
			if line[0] == 'u' {
				fields = 11
			}
			parts := strings.SplitN(line, " ", fields)
			if len(parts) != fields || len(parts[1]) != 2 || parts[fields-1] == "" {
				return Checkout{}, fmt.Errorf("incomplete Git status record")
			}
			c.Changes = append(c.Changes, Change{Path: parts[fields-1], Code: parts[1], Conflict: line[0] == 'u'})
		default:
			return Checkout{}, fmt.Errorf("unrecognized Git status record")
		}
	}
	if !haveHead || !haveBranch {
		return Checkout{}, fmt.Errorf("missing Git status headers")
	}
	return c, nil
}
