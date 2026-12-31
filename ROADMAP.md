# Roadmap

What's decided but not built yet. AGENTS.md says how to build; this says what
comes next and why. Update it when a decision changes or a stage ships.
Individual work items and open questions are tracked as issues in pm (see
AGENTS.md); decisions made there land here.

## Done

- **pm pilot:** projects and issues over Connect, gRPC and MCP; memory and
  SQLite stores.
- **Stage 1, accounts:** users, workspaces with owner/editor/viewer members,
  API keys (`Authorization: Bearer fnd_…`), access checks on every method,
  AIP-160 filters, `order_by` and sealed page tokens on every List.
- **Protos as the single source:** field behavior decides what Update may
  change, protovalidate rules hold every limit, and MCP tool schemas, field
  docs and hints are generated from proto comments and annotations.
- **`update_mask: "*"` dropped:** protojson rejects it, so it only ever
  worked over gRPC. Clients name the fields to change. Adding it back later
  wouldn't break anyone; removing it after clients relied on it would.

## Next: stage 2, signing in from a browser

### Decisions already made

- **Each app keeps its own accounts.** Users, workspaces and sessions live in
  the app's database, next to its data, so there is one file to back up. The
  code is shared through `platform/accounts`; the data is not. Someone running
  two apps signs in to both through their provider. A separate accounts server
  was rejected: people would have to run two services just to try one app.
- **Audience is self-hosters.** The app must work right after install with
  nothing else to set up.
- **Registration setting:** `closed` (default: admins add users) or `open`
  (anyone who can reach the server may sign up). Each outside provider also
  gets its own "create accounts on first sign-in" switch, so someone running
  Authentik can admit whoever it accepts while password sign-up stays
  closed.
- **Passwords and outside providers, both.** Passwords so it works with no
  setup; OpenID Connect so one piece of code covers Authentik, Authelia,
  Pocket ID, Keycloak and Google. Admins can turn passwords off.
- **First admin:** a one-time setup link, printed to the log when the server
  starts with no users, or `pm-server create-user -admin`. This is safer than
  "the first person to sign up becomes admin".
- **Invites are postponed; admins add people.** Invites were to let owners
  add members by email with the same answer whether or not the email has an
  account. That's why `LookupUser` was removed and `ListUsers` is admin-only.
  Without invites, how owners add members is decided with step 4.
- **Password links without email:** an admin makes a one-time link, good
  for 24 hours, and hands it over. New accounts get their first password
  this way, and people who forgot theirs a new one.
- **Pages:** server-rendered with Go's `html/template` and one stylesheet,
  built into the binary: no JavaScript and no front-end build step. Account
  pages (sign in, sign up, first-admin setup, password links, API keys,
  sessions, workspace members, admin user list) live in `platform/accounts`
  so every app gets them; each app adds pages for its own data (pm: projects
  and issues). Pages are an adapter like Connect and MCP: they call the
  services and translate, never decide.
- **Signing in happens only on the pages.** Turning a password or a
  provider sign-in into a session is a service method the pages call, not an
  API method: programs keep using API keys. Sessions are an API resource
  (list and revoke your sessions), and so will invites be when they come. A
  sign-in API method can be added later without breaking anyone.
- **Sessions** last 30 days from their last use. A session cookie also
  authenticates API calls, so pages may call the API later.
- **Settings are flags, each with a matching environment variable**
  (`-registration` and `PM_REGISTRATION`; the prefix is per app). Outside
  providers are environment variables named by provider. A `.env` file is
  loaded by `make run` and by Docker Compose, never by the binary, so the
  same binary behaves the same in every folder. `-url` names the server's
  public address: providers need it to send people back, and an `https`
  address turns on secure-only cookies.

### Build order, one commit each

1. ~~Password sign-in: settings, sessions, passwords, first-admin setup
   link, sign-in, sign-up and sign-out pages, session cookies on the API.~~
   Done.
2. ~~Your account: API keys, sessions, display name and password pages.~~
   Done.
3. ~~Admin users page, password links (for new accounts and resets) and
   `pm-server password-link`.~~ Done.
4. The workspace members page.
5. Outside providers (OpenID Connect).
6. pm's projects and issues pages.

### Packages

| Part | Package |
|---|---|
| Checking a provider's sign-in token | `github.com/coreos/go-oidc/v3` with `golang.org/x/oauth2` (PKCE included) |
| Password hashing | `golang.org/x/crypto/argon2` (argon2id; not bcrypt, which silently ignores anything past 72 bytes) |
| Blocking requests from other sites | `net/http.CrossOriginProtection` (standard library) |
| Limiting sign-in attempts | `golang.org/x/time/rate` |
| Random secrets | `crypto/rand.Text` |

Write sessions and roles ourselves. A session is a random secret: store only
its SHA-256 and look it up on each request, the same way API keys work. Session
libraries keep their own tables outside our storage layer and its tests.
Permission engines (Casbin, OpenFGA) are far heavier than three roles need.
Whole auth servers (Kratos, Zitadel) were ruled out because they run as a
separate service.

**Never issue our own signed tokens (JWTs).** Sessions and keys are random
values checked against the database, so they can be revoked at once. We only
*check* providers' tokens, and go-oidc does that.

### Security rules, each with its own test

- Link a provider account to a user by the provider's user ID (issuer +
  subject), never by email alone. The one exception: an admin created the
  account with that email and the provider says the email is verified.
- A wrong email and a wrong password take the same time and give the same
  error, so nobody can probe which emails have accounts.
- Signing in issues a new session, so a session planted beforehand is useless.
- After sign-in, only redirect to our own pages.
- Cookies are `HttpOnly`, `SameSite=Lax`, and `Secure` behind HTTPS.
- Sign-in, sign-up and password link methods get entries in the accounts
  `authz_test.go` like every other method.

## Later, not planned

- Invites: owners invite people to a workspace by email, with a one-time
  link. Postponed; admins add people for now.
- Stage 3, email (needs SMTP): sign-in codes, self-service password reset,
  emailed invites. Skipped for now.
- Passkeys.
- Browser sign-in for MCP clients (OAuth); MCP uses API keys today.
- API keys limited to one workspace.
- Deleting users (today they can only be disabled).
- Issue assignees and an activity history.
