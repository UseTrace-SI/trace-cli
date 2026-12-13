package cli

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/UseTrace-SI/trace-cli/internal/notesig"
	"github.com/spf13/cobra"
)

func keysCommand(jsonOutput *bool) *cobra.Command {
	cmd := &cobra.Command{Use: "keys", Short: "Manage the key that signs this install's Trace notes"}
	cmd.AddCommand(&cobra.Command{Use: "export", Short: "Print this install's public note signing key, creating the key if needed",
		Long: "Prints the line that lists this install's public key in a repository's " + notesig.TrustFile + " file. " +
			"Commit that line so `trace why`, `trace blame` and `trace notes verify` treat notes signed by this install as trusted. " +
			"The private key stays in TRACE_HOME (" + notesig.KeyFile + ", mode 0600) and is never printed.",
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			key, err := notesig.LoadOrCreateKey()
			if err != nil {
				return err
			}
			pub := key.Public().(ed25519.PublicKey)
			if *jsonOutput {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]string{"algorithm": notesig.Algorithm,
					"public_key": base64.StdEncoding.EncodeToString(pub), "key_id": notesig.KeyID(pub), "line": notesig.TrustLine(pub)})
			}
			_, err = fmt.Fprintln(c.OutOrStdout(), notesig.TrustLine(pub))
			return err
		}})
	return cmd
}
