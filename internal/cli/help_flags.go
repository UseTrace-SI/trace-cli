package cli

import (
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// useShortSwitchHelp makes help for root and its subcommands list switches as
// --json. pflag 1.1 lists them as --json[=true|false], which hides the names.
func useShortSwitchHelp(root *cobra.Command) {
	cobra.AddTemplateFunc("flagUsages", flagUsages)
	root.SetUsageTemplate(strings.NewReplacer(
		".LocalFlags.FlagUsages", "flagUsages .LocalFlags",
		".InheritedFlags.FlagUsages", "flagUsages .InheritedFlags",
	).Replace(root.UsageTemplate()))
}

func flagUsages(flags *pflag.FlagSet) string {
	shown := pflag.NewFlagSet("", pflag.ContinueOnError)
	shown.SortFlags = flags.SortFlags
	flags.VisitAll(func(f *pflag.Flag) {
		entry := *f
		if f.Value.Type() == "bool" {
			entry.Value = switchValue{f.Value}
		}
		shown.AddFlag(&entry)
	})
	return shown.FlagUsages()
}

// switchValue is a bool flag's value under the type name pflag lists plainly.
type switchValue struct{ pflag.Value }

func (switchValue) Type() string { return "boolfunc" }
