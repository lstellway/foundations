// Package flagenv lets every flag of a command also be set through an
// environment variable, so a server can be configured by flags when run
// by hand and by environment variables in Docker Compose, Kubernetes or
// systemd. The variable's name is the app's prefix and the flag's name in
// upper case, with dashes as underscores: -client-ip-header is
// PM_CLIENT_IP_HEADER for the prefix "PM_". A flag given on the command
// line wins over its variable.
//
// Commands do not read .env files: the same binary behaves the same in
// every folder. Docker Compose and the Makefile's run target load them.
package flagenv

import (
	"flag"
	"fmt"
	"strings"
)

// Name returns the environment variable for the flag named flagName.
func Name(prefix, flagName string) string {
	return prefix + strings.ToUpper(strings.ReplaceAll(flagName, "-", "_"))
}

// Parse parses args into flags, then sets every flag that args left out
// from its environment variable, if lookup finds one. Pass os.LookupEnv
// as lookup. Each flag's usage names its variable.
func Parse(flags *flag.FlagSet, prefix string, args []string, lookup func(string) (string, bool)) error {
	flags.VisitAll(func(f *flag.Flag) {
		f.Usage += fmt.Sprintf(" (env %s)", Name(prefix, f.Name))
	})
	if err := flags.Parse(args); err != nil {
		return err
	}
	given := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { given[f.Name] = true })
	var err error
	flags.VisitAll(func(f *flag.Flag) {
		if err != nil || given[f.Name] {
			return
		}
		name := Name(prefix, f.Name)
		if v, ok := lookup(name); ok {
			if setErr := flags.Set(f.Name, v); setErr != nil {
				err = fmt.Errorf("%s: %w", name, setErr)
			}
		}
	})
	return err
}
