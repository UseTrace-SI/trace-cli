package cli

import "os"

// accessible reports whether screen-reader-friendly output is requested via
// the ACCESSIBLE environment variable (Entire-compatible convention).
func accessible() bool {
	v := os.Getenv("ACCESSIBLE")
	return v == "1" || v == "true" || v == "yes"
}
