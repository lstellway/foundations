package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/platform/accounts"
	"github.com/lstellway/foundations/platform/accounts/pages"
	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/flagenv"
	"github.com/lstellway/foundations/platform/web"
)

// The commands below run on the server's machine, against its database,
// with full rights. They go through the API layer, so its rules still
// apply. Like serve's, their flags can be set by environment variables,
// such as PM_DB.

// createUser creates a user, as an admin would.
func createUser(ctx context.Context, args []string, stdout io.Writer, env lookupEnv) error {
	flags := flag.NewFlagSet("create-user", flag.ContinueOnError)
	dbPath := flags.String("db", "", "SQLite database file (required)")
	email := flags.String("email", "", "the user's email address (required)")
	name := flags.String("name", "", "the user's display name (required)")
	admin := flags.Bool("admin", false, "make the user an admin")
	if err := parse(flags, args, env, "db", "email", "name"); err != nil {
		return err
	}
	a, err := openApp(ctx, *dbPath, accounts.Config{})
	if err != nil {
		return err
	}
	defer a.close()

	sys := auth.NewContext(ctx, auth.SystemCaller)
	created, err := a.accounts.CreateUser(sys, &accountsv1.CreateUserRequest{
		User: &accountsv1.User{DisplayName: *name, Email: *email, Admin: *admin},
	})
	if err != nil {
		return err
	}
	user := created.GetUser()
	asUser := auth.NewContext(ctx, auth.Caller{User: user.GetName()})
	workspaces, err := a.accounts.ListWorkspaces(asUser, &accountsv1.ListWorkspacesRequest{})
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Created user %s (%s).\n", user.GetName(), user.GetEmail())
	for _, ws := range workspaces.GetWorkspaces() {
		fmt.Fprintf(stdout, "Their workspace %q is %s.\n", ws.GetDisplayName(), ws.GetName())
	}
	fmt.Fprintf(stdout, "Give them a link to set their password with: pm-server password-link -db %s -email %s -url <the address people reach the server at>\n", *dbPath, user.GetEmail())
	fmt.Fprintf(stdout, "Create an API key for them with: pm-server create-key -db %s -email %s -name \"...\"\n", *dbPath, user.GetEmail())
	return nil
}

// createKey creates an API key for a user and prints its secret, alone on
// stdout so scripts can capture it.
func createKey(ctx context.Context, args []string, stdout io.Writer, env lookupEnv) error {
	flags := flag.NewFlagSet("create-key", flag.ContinueOnError)
	dbPath := flags.String("db", "", "SQLite database file (required)")
	email := flags.String("email", "", "email address of the user the key acts for (required)")
	name := flags.String("name", "", "what the key is for, such as \"Laptop agent\" (required)")
	readOnly := flags.Bool("read-only", false, "only allow the key to read")
	if err := parse(flags, args, env, "db", "email", "name"); err != nil {
		return err
	}
	a, err := openApp(ctx, *dbPath, accounts.Config{})
	if err != nil {
		return err
	}
	defer a.close()

	sys := auth.NewContext(ctx, auth.SystemCaller)
	user, err := a.userByEmail(sys, *email)
	if err != nil {
		return err
	}
	key, err := a.accounts.CreateApiKey(sys, &accountsv1.CreateApiKeyRequest{
		Parent: user.GetName(),
		ApiKey: &accountsv1.ApiKey{DisplayName: *name, ReadOnly: *readOnly},
	})
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, key.GetSecret())
	return nil
}

// passwordLink prints a link that lets a user set their password, for an
// admin to send them. It is how someone created here gets a password, and
// how an admin who forgot theirs gets back in.
func passwordLink(ctx context.Context, args []string, stdout io.Writer, env lookupEnv) error {
	flags := flag.NewFlagSet("password-link", flag.ContinueOnError)
	dbPath := flags.String("db", "", "SQLite database file (required)")
	email := flags.String("email", "", "email address of the user whose password the link sets (required)")
	publicURL := flags.String("url", "", `address people reach the server at, as for serve (default: http:// and -addr)`)
	addr := flags.String("addr", "localhost:8080", "address the server listens on, as for serve")
	passwords := flags.Bool("passwords", true, "whether the server allows signing in with a password, as for serve")
	if err := parse(flags, args, env, "db", "email"); err != nil {
		return err
	}
	u, err := siteURL(*publicURL, *addr)
	if err != nil {
		return err
	}
	a, err := openApp(ctx, *dbPath, accounts.Config{PasswordsOff: !*passwords})
	if err != nil {
		return err
	}
	defer a.close()

	sys := auth.NewContext(ctx, auth.SystemCaller)
	user, err := a.userByEmail(sys, *email)
	if err != nil {
		return err
	}
	link, err := a.accounts.CreatePasswordLink(sys, user.GetName())
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Send this link to %s so they can set their password. It works once, until %s. Making another link cancels this one.\n%s\n",
		user.GetEmail(), web.DateTime(link.ExpireTime), pages.PasswordLink(u, link.Secret))
	return nil
}

// userByEmail returns the user with email.
func (a *app) userByEmail(ctx context.Context, email string) (*accountsv1.User, error) {
	users, err := a.accounts.ListUsers(ctx, &accountsv1.ListUsersRequest{Filter: "email = " + strconv.Quote(email)})
	if err != nil {
		return nil, err
	}
	if len(users.GetUsers()) == 0 {
		return nil, fmt.Errorf("no user has the email %q", email)
	}
	return users.GetUsers()[0], nil
}

// adoptProjects moves projects from before workspaces into a workspace.
func adoptProjects(ctx context.Context, args []string, stdout io.Writer, env lookupEnv) error {
	flags := flag.NewFlagSet("adopt-projects", flag.ContinueOnError)
	dbPath := flags.String("db", "", "SQLite database file (required)")
	workspace := flags.String("workspace", "", `workspace to move the projects into, as "workspaces/..." (required)`)
	if err := parse(flags, args, env, "db", "workspace"); err != nil {
		return err
	}
	a, err := openApp(ctx, *dbPath, accounts.Config{})
	if err != nil {
		return err
	}
	defer a.close()

	sys := auth.NewContext(ctx, auth.SystemCaller)
	if _, err := a.accounts.GetWorkspace(sys, &accountsv1.GetWorkspaceRequest{Name: *workspace}); err != nil {
		return err
	}
	n, err := a.sqlite.AdoptLegacyProjects(ctx, *workspace)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Moved %s into %s.\n", projects(n), *workspace)
	return nil
}

// projects returns "1 project" or "n projects".
func projects(n int) string {
	if n == 1 {
		return "1 project"
	}
	return fmt.Sprintf("%d projects", n)
}

// parse parses a command's flags, and their environment variables, and
// fails if any of the required ones is empty.
func parse(flags *flag.FlagSet, args []string, env lookupEnv, required ...string) error {
	if err := flagenv.Parse(flags, envPrefix, args, env); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("%s: unexpected argument %q", flags.Name(), flags.Arg(0))
	}
	var missing []error
	for _, name := range required {
		if flags.Lookup(name).Value.String() == "" {
			missing = append(missing, fmt.Errorf("%s: -%s is required", flags.Name(), name))
		}
	}
	return errors.Join(missing...)
}
