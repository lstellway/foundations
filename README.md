# foundations

Shared foundations for a family of Go applications, and the apps built on them.
The first app, `pm`, is a small project management service that serves as the pilot.

## Layers

Each app has three layers, and each layer can be understood and tested on its own:

```
Protocols   gRPC · gRPC-Web · HTTP/JSON (Connect) · MCP · pages     thin adapters, no rules
   │
API         service: implements the API defined in proto/     every business rule
   │
Storage     interface + implementations (memory, SQLite)     saves and loads, nothing more
```

The rules that keep them separate:

1. **The API is defined once, in `proto/`.** Each protocol exposes that same API.
   Add a method there, implement it in the service, and it can be served over
   every protocol.
2. **Protocol adapters never touch storage** and contain no business rules. They
   translate requests and errors and nothing else.
3. **The service knows nothing about protocols.** It takes and returns proto
   messages and reports problems as `platform/errs` errors, which each adapter
   maps to its own form.
4. **Storage knows nothing about API rules.** It converts proto messages to its
   own rows at its boundary. Work that must succeed or fail together goes through
   `Store.Atomic`.
5. **The service decides who may do what.** Adapters pass the request's
   credentials on, and the service checks them, so every protocol enforces the
   same access rules.
6. **Apps never import each other.** Code under `apps/<app>/internal/` is private
   to that app (Go's compiler enforces this). Apps share code only through `platform/`.

## Layout

```
proto/pm/v1/                 pm's API definition (buf)
proto/accounts/v1/           the accounts API every app serves
proto/validate/v1/           validation rules of our own, such as a calendar date
gen/                         generated Go code, committed; run `make generate`
platform/                    shared by all apps
  accounts/                  users, workspaces, API keys, sessions, signing in and access, as an API layer
    storage/                 its storage: interface, storagetest, memory, sqlite
    mcptools/                its MCP tools
    pages/                   its browser pages: sign in, sign up, setup, your account, password links, admin
  auth/                      who is calling, carried from protocol to service
  errs/                      error model
  listing/                   List filters and order_by: parsing, matching, sorting
    listingtest/             checks a store's List against the reference rules
  pagination/                page size and page token conventions
  fieldmask/                 update mask conventions, from field behavior
  apitest/                   checks that tests cover every RPC in the protos
  rank/                      sort keys for lists people order by hand
  resname/                   resource name parsing
  validation/                checks resources against the rules in their protos
  sqlitedb/  memdb/          the database an app's storage modules share
  connectx/                  Connect adapter (gRPC, gRPC-Web, HTTP/JSON)
  mcpx/                      MCP adapter: API methods as MCP tools
  web/                       what every app's pages share: layout, stylesheet, cookies, headers
  flagenv/                   every command flag can also be an environment variable
  protodoc/                  proto comments at run time, and the plugin that generates them
tools/                       developer tools with large dependency trees (api-linter)
apps/pm/
  cmd/pm-server/             wires the layers together, serves them, and sets up users
  internal/service/          API layer
  internal/storage/          storage interface
    storagetest/             conformance suite every implementation must pass
    memory/  sqlite/         implementations
  internal/mcptools/         which methods are MCP tools, and how they're described
```

## Develop

Requires Go and [buf](https://buf.build/docs/installation).

```sh
make            # generate, lint (buf, Google's api-linter, go vet, gofmt), test
go run ./apps/pm/cmd/pm-server   # in memory; logs a throwaway admin's password and API key
```

To keep data, copy `.env.example` to `.env` (it sets `PM_DB=pm.db`) and run
`make run`. On an empty database the server logs a one-time link: open it
to create the first admin, then sign in at http://localhost:8080. Every
setting is a flag and an environment variable; `pm-server -h` lists them.

Programs use API keys. To set up from the command line instead:

```sh
go run ./apps/pm/cmd/pm-server create-user -db pm.db -email you@example.com -name "You" -admin
go run ./apps/pm/cmd/pm-server password-link -db pm.db -email you@example.com   # a link to set a password
KEY=$(go run ./apps/pm/cmd/pm-server create-key -db pm.db -email you@example.com -name "Laptop")
go run ./apps/pm/cmd/pm-server -db pm.db
```

`create-user` prints the user's personal workspace. Try it:

```sh
# HTTP/JSON
curl -X POST localhost:8080/accounts.v1.WorkspaceService/ListWorkspaces \
  -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' -d '{}'
curl -X POST localhost:8080/pm.v1.ProjectService/CreateProject \
  -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -d '{"parent":"workspaces/<id>","project":{"displayName":"Roadmap"}}'
curl -X POST localhost:8080/pm.v1.IssueService/CreateIssue \
  -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -d '{"parent":"workspaces/<id>/projects/<id>","issue":{"title":"Draft plan","status":"STATUS_TODO"}}'
curl -X POST localhost:8080/pm.v1.IssueService/ListIssues \
  -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -d '{"parent":"workspaces/<id>/projects/<id>","filter":"status = STATUS_TODO AND creator = \"users/me\"","orderBy":"priority desc"}'

# gRPC
buf curl --protocol grpc --http2-prior-knowledge --schema proto \
  -H "Authorization: Bearer $KEY" \
  http://localhost:8080/pm.v1.ProjectService/ListProjects -d '{"parent":"workspaces/<id>"}'

# MCP (e.g. Claude Code)
claude mcp add --transport http pm http://localhost:8080/mcp --header "Authorization: Bearer $KEY"
```

A database from before workspaces keeps its projects out of reach until you
move them into a workspace: `pm-server adopt-projects -db pm.db -workspace workspaces/<id>`.

## Users and access

- Programs send an API key as `Authorization: Bearer <key>`. A key acts as
  the user who created it, can be limited to reading, and can expire. The
  server keeps only a fingerprint of it.
- People sign in on the server's pages, with a password. That starts a
  session, kept in a cookie, which works for the pages and the API (but not
  MCP) and ends 30 days after its last use. Signing in is not an API method:
  only the pages do it. Requests from other sites that would change
  something are refused, since browsers send cookies with them.
- At `/account`, people change their name and password, create and delete
  API keys (the secret is shown once), and sign out their other sessions.
  Changing a password signs out every other session; API keys keep working.
- Registration is closed by default: admins add people. With
  `-registration open`, anyone who can reach the server may sign up.
  `-passwords=false` turns passwords off.
- An app's data lives in workspaces. Each member of a workspace is a viewer
  (reads), an editor (also changes data) or an owner (also manages the
  workspace and its members). Every user gets a personal workspace.
- Admins manage users at `/admin/users`: they create, list, change,
  disable and enable them, but can't disable themselves or remove their
  own admin role. The server sends no email, so for each person added, and
  whenever someone forgets their password, an admin gets a one-time link,
  good for 24 hours, to send them. Using it sets the password and signs
  out every other session. A new link, a changed password or email, or
  disabling the user ends the link. `pm-server password-link` prints one
  from the command line. Making and using a link is logged. Admins get no
  access to workspaces they aren't members of. Other users see only
  someone else's name and display name, never their email.
- The accounts API (`UserService`, `WorkspaceService`, `ApiKeyService`,
  `SessionService`) and its pages are shared code in `platform/accounts`. Each app serves it and keeps its
  accounts in the same database as its own data, so a self-hosted app stands
  alone.

## Adding an API method

1. Define the RPC and its messages in `proto/`, then run `make generate`.
2. Implement it in the app's `internal/service` and add tests there.
3. If it needs new storage, add it to the storage interface, add a case to
   `storagetest`, and implement it in each store.
4. If agents should use it, register it in `internal/mcptools`.

gRPC and HTTP/JSON pick it up with no further changes.

## API conventions

These follow [Google's API design guides](https://google.aip.dev):

- Resources have names like `workspaces/{workspace}`, assigned by the server.
  Child resources extend their parent's name:
  `workspaces/{workspace}/projects/{project}/issues/{issue}`.
- `users/me` stands for the caller wherever a user name is expected.
- Standard methods: `Get`, `List`, `Create`, `Update`, `Delete`. Anything else
  is a custom method named for what it does, such as `MoveIssue`, or a state
  change such as `DisableUser`. Fields the server sets, such as a user's
  `state`, are marked `OUTPUT_ONLY` and change only through those methods.
- `List` is the one way to find resources. It takes:
  - `filter`, in the [AIP-160](https://google.aip.dev/160) syntax:
    `status = STATUS_TODO AND (priority >= PRIORITY_HIGH OR labels:"bug")`.
    Comparisons are `= != < <= > >=`, combined with `AND`, `OR` (which binds
    tighter than `AND`), `NOT` and parentheses. `:` tests whether a list
    field holds a value. Text goes in quotes, enums by value name, times as
    RFC 3339 and dates as `"2026-01-31"`. An unset date is `""` and never
    matches `<` or `>`. Wildcards, functions and nested fields are not
    supported. Each method documents which fields it filters on.
  - `order_by`, such as `"priority desc, title"`. Ties are broken by name.
  - `page_size` and `page_token`. A token is opaque and works only with the
    same parent, `filter` and `order_by` it came from.
  Field names can be written as in proto (`due_date`) or JSON (`dueDate`).
- `Update` takes an `update_mask` naming the fields to change; a named field
  you leave empty is cleared. Without one, it changes the fields you set.
  The wildcard `"*"` is not supported, since JSON clients can't send it. Fields marked `OUTPUT_ONLY`, `IMMUTABLE` or
  `IDENTIFIER` in the proto can't be updated.
- Limits on what a field may hold (lengths, counts, formats) are
  [protovalidate](https://protovalidate.com) rules in the proto, such as
  `(buf.validate.field).string.max_len = 200`. A request that breaks one
  fails with `invalid_argument`, naming the field: `issue.title: must be at
  most 500 characters`.
- Without permission, a request fails with `permission_denied`, whether or not
  the resource exists. `not_found` means you have access and it doesn't exist.
- Every resource has an `etag`. Send it back on update or delete to fail with
  `aborted` instead of overwriting someone else's change.
- Deleting a resource that still has children fails with `failed_precondition`
  unless the request sets `force`, which deletes the children too.
