package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/UseTrace-SI/trace-cli/internal/explain"
	"github.com/UseTrace-SI/trace-cli/internal/notesig"
)

// openAttribution opens the history for repoFlag's repository and refreshes
// hints from its Trace notes. A notes problem is reported on warn and does
// not stop a repository with local history from answering.
func openAttribution(ctx context.Context, repoFlag string, warn io.Writer) (*explain.Source, error) {
	return openAttributionWith(ctx, repoFlag, warn, nil)
}

// openAttributionWith is openAttribution with the trusted keys trustFor
// returns, instead of the working tree's .trace-keys, when it is set.
func openAttributionWith(ctx context.Context, repoFlag string, warn io.Writer, trustFor func(root string) (notesig.Trust, error)) (*explain.Source, error) {
	root, err := rootFromFlag(repoFlag)
	if err != nil {
		return nil, err
	}
	// Problems in the working tree's trust file are reported by `trace
	// notes verify`; the keys that could be read still count.
	trust, _ := notesig.RepositoryTrust(root)
	if trustFor != nil {
		if trust, err = trustFor(root); err != nil {
			return nil, err
		}
	}
	return explain.Open(ctx, root, trust, warn, false)
}

// committedTrust returns a trustFor that reads the keys committed at rev and
// reports problems with them on warn.
func committedTrust(rev string, warn io.Writer) func(root string) (notesig.Trust, error) {
	return func(root string) (notesig.Trust, error) {
		sha, err := resolveOne(root, rev)
		if err != nil {
			return notesig.Trust{}, err
		}
		trust, problems := notesig.CommittedTrust(root, sha)
		for _, p := range problems {
			fmt.Fprintf(warn, "warning: %s at %s: %v\n", notesig.TrustFile, shortSHA(sha), p)
		}
		return trust, nil
	}
}
