# Agent instructions

Read `README.md` first. It explains the layers, the rules that separate them,
the layout and the API conventions. This file adds what you need to change the
code safely. `ROADMAP.md` holds what's decided but not built yet; read it
before starting a new feature.

Work items (what to do next, open questions, progress) are issues in pm
itself, in the maintainer's long-lived instance, reached through the `pm` MCP
server when it's configured. Issues are the to-do list, not the record: when
an issue settles a decision or a rule, write it into `ROADMAP.md` or this file
in the same PR, so the repo still holds the reasoning if pm's data is lost.

## Commands

```sh
make                   # generate, lint, test: run before calling work done
make generate          # after any change under proto/
go test ./apps/pm/...  # one app
go test -run TestName ./path/to/pkg
go run ./apps/pm/cmd/pm-server -db pm.db   # omit -db for an in-memory store
make run               # pm-server with the settings in .env (see .env.example)
go run ./apps/pm/cmd/pm-server create-user -db pm.db -email you@example.com -name You -admin
go run ./apps/pm/cmd/pm-server create-key -db pm.db -email you@example.com -name Laptop
go run ./apps/pm/cmd/pm-server password-link -db pm.db -email you@example.com   # link to set a password
```

Without `-db`, the server logs a throwaway admin's password and API key. Send
keys as `Authorization: Bearer <key>`; sign in with the password at
http://localhost:8080. Every flag is also an environment variable (`-db` is
`PM_DB`).

Requires Go (version in `go.mod`) and `buf`. The protoc plugins are pinned in
`go.mod`'s `tool` block and api-linter in `tools/go.mod`; don't install them
separately.

## Keep the layers apart

- Business rules (who may do what, validation, defaults, etag checks, name
  assignment) belong in the service. Not in storage, not in a protocol adapter.
- Every service method checks access first. App methods call
  `Authorizer.Authorize` with the workspace in the resource name and the role
  they need (viewer to read, editor to change). An unchecked method is a
  security bug: `authz_test.go` calls each method as each role, and fails
  until every RPC in the protos is in its table.
- The service returns `platform/errs` errors (`errs.New`, `errs.Wrap`). Never
  return protocol errors such as `*connect.Error` from it.
- Storage returns its sentinel errors (`storage.ErrNotFound`,
  `storage.ErrAlreadyExists`). The service turns them into `errs` codes.
- Adapters (`platform/connectx`, `platform/mcpx`, `platform/auth`'s middleware,
  the pages in `platform/accounts/pages` and `platform/web`,
  `internal/mcptools`, `cmd/`) only translate. They pass credentials on but never
  reject a request themselves. If an adapter needs an `if` about the domain,
  that rule belongs in the service.
- Reuse the shared conventions in `platform/` instead of re-implementing them:
  `fieldmask` for Update methods, `listing` and `pagination` for List, `rank`
  for manual ordering, `resname` for parsing resource names, `accounts` for
  users, workspaces and access.
- A List method checks access, then calls `pager.Parse` with the resource's
  schema and the parent the caller may see, rewrites `users/me` in user
  fields (`Caller.ReplaceMe` with `listing.MapValues`), calls the store, and
  finishes with `pagination.Page`. The parent goes into the page token, so a
  token from one caller's list is useless in another's.
- Code moves to `platform/` only when it has nothing app-specific in it.
  An app never imports another app.

## Protobuf

- Never edit `gen/` by hand. Regenerate and commit it with the proto change. CI
  fails if they disagree.
- Every RPC gets its own `XxxRequest` and `XxxResponse` messages (buf lint).
- Follow the AIP conventions in the README: resource names, standard methods,
  `update_mask`, `etag`, paging.
- Treat published fields as permanent: don't renumber, retype or reuse them.
  To remove one, `reserve` its number and name. CI runs `buf breaking` on PRs.
- `make lint` runs Google's api-linter. Annotate every resource
  (`google.api.resource`), every reference to one (`resource_reference`) and
  every field's behavior (`REQUIRED`, `OPTIONAL`, `OUTPUT_ONLY`,
  `IMMUTABLE`), and comment everything. To break a rule in one place,
  disable it there with a `(-- api-linter: rule=disabled ... --)` comment
  that says why; rules we break everywhere are in `api-linter.yaml`.
- Comments are the API's documentation, and agents read them too: MCP tool
  schemas carry them, without the `(-- ... --)` notes. Write them for
  someone calling the API.
- Fields the server sets (a user's `state`) are `OUTPUT_ONLY`. Change them
  with a state method such as `DisableUser`, not through Update.
- Field behavior decides what Update may change: `fieldmask.Resolve` allows
  fields marked `REQUIRED` or `OPTIONAL`, except `IDENTIFIER`, `OUTPUT_ONLY`,
  `IMMUTABLE` and `etag`. Each module's `TestUpdatableFields` pins the
  result, so a proto edit cannot open a field to updates unnoticed. Rules
  narrower than that (who may change which field) stay in the service.
- Write a resource's limits (required, lengths, counts, formats, enums
  restricted to defined values) as protovalidate rules on its fields, not
  in Go and not in its comment. Put them on resource messages, never on
  requests: an Update request holds only the changed fields. The service
  checks the resource it is about to save with `validation.Check`, after
  filling defaults or merging the update. Rules that need the clock or
  other records (a time in the future, a unique name) stay in the service,
  after that call. For a rule with no built-in, write a CEL rule with a
  `message` such as "must not be blank"; agents see that message in the
  tool schema. A rule that fits more than one field goes in
  `proto/validate/v1` as a predefined rule, such as
  `(buf.validate.field).string.(validate.v1.date) = true`. A CEL expression
  must return false for bad input, never fail: a failed conversion
  (`int()`, `timestamp()`) becomes an internal error, not
  `invalid_argument`. Guard it, as the date rule does with a pattern before
  `int()`.
- `buf.yaml` pins protovalidate's protos to the commit that
  `buf.build/go/protovalidate`'s generated code was built from. Update the
  two together.
- Mark read-only methods `option idempotency_level = NO_SIDE_EFFECTS;`. This
  lets them be called with HTTP GET, and is what the access tests use to
  decide whether a method reads or writes.

## Storage

- A new storage method needs, in this order: the interface in `storage.go`,
  cases in `storagetest`, and an implementation in every store (`memory`,
  `sqlite`). Each store's tests run the shared suite.
- Stores must not alias messages. Clone what you save and what you return
  (`proto.CloneOf`).
- Work that must succeed or fail together goes in `Store.Atomic`. The unit of
  work travels in the context passed to the callback: call store methods with
  that context, never the outer one. Name it `ctx` so it hides the outer one.
  With the memory store, the outer context deadlocks; with SQLite, it runs
  outside the transaction.
- An app's stores and the accounts store share one database
  (`platform/sqlitedb` or `platform/memdb`), so a unit of work can span them.
  Each module keeps its own tables and migrations, with no foreign keys
  between modules.
- SQLite migrations are numbered files in each module's `sqlite/migrations/`,
  applied in order. Never edit one that has been committed; add a new file.
  Tables are `STRICT`, and times are stored as Unix nanoseconds.
- `List` is the only way to find records: no `GetByEmail` and the like. To
  find by a new field, add it to the resource's `listing.Schema` in
  `storage.go`. Each store's `List` takes a `listing.Query` (filter, order,
  cursor, limit) plus the parent it is scoped to. An empty parent lists
  nothing. The memory store applies it with `listing.Select`; SQLite maps
  fields to columns with `sqlitedb.Columns` (checked against the schema in
  `New`) and needs an index for each sortable field. `storagetest` checks
  every List with `listingtest.Check`, which compares random filters, orders
  and page walks against the reference rules.
- Keep the build free of cgo. That's why the SQLite driver is `modernc.org/sqlite`.

## Tests

- Service tests use the memory store and set `s.now` to a fixed clock. pm's
  business-rule tests use `allowAll` in place of accounts; access is tested
  with the real accounts service in `authz_test.go`. Accounts has its own
  `authz_test.go`, calling every method as every kind of caller.
- Compare proto messages with `cmp.Diff(want, got, protocmp.Transform())`.
- `apps/pm/cmd/pm-server/main_test.go` calls the services over Connect, gRPC
  and MCP, with and without credentials. When you add a service, extend it so
  every protocol is covered. `TestEveryMethodIsServed` already checks that
  every RPC in the protos is mounted and that only `NO_SIDE_EFFECTS` methods
  answer GET.
- `platform/apitest` lists a proto package's methods for tests like these.
  Check a table against the protos with `apitest.CheckCovered` instead of
  relying on people to remember to extend it.
- Run the race detector (`make test` does).

## MCP tools

Expose a method to agents by registering it in `internal/mcptools` (or
`platform/accounts/mcptools`) with a name, title and description. Methods that
change who can reach what (users, members, API keys, sessions) stay off MCP.

`mcpx.AddMethod` derives the rest from the protos:

- Input and output schemas come from the request and response messages. Each
  field is described by its proto comment (generated into `gen/` by
  `platform/protodoc`), enum values by theirs, and `OUTPUT_ONLY` fields are
  marked read-only. Validation rules become `maxLength`, `maxItems`,
  `uniqueItems` and `format`, and CEL rules' messages join the description.
  So write field docs in the proto, where every client sees them, and keep
  the tool description to what fields can't say: an example call, which
  fields are required, and which other tools to use.
- Hints come from the RPC: read-only for `NO_SIDE_EFFECTS`, destructive for
  every other method except `Create...`. Don't set them by hand.

`TestToolsAreDescribed` in `main_test.go` fails if a tool's hints or field
descriptions are missing. List tools include the schema's filter and order
help (`Schema.Describe`, through the service's `...ListHelp` functions).

## Pages

Browser pages are an adapter like Connect and MCP: a handler reads the form,
calls the service with the request's context (the auth middleware has put
the caller in it), and renders the outcome with `web.Render`, turning errors
into messages with `web.Status`. Shared pieces live in `platform/web`; the
account pages in `platform/accounts/pages`; an app's own pages under its
`internal/`.

- Templates are `html/template` files embedded in the binary, parsed with
  `web.Page` so they share the layout. No JavaScript.
- Every redirect to an address a request supplied goes through
  `web.LocalPath`, so a link can't send someone to another site.
- The whole server sits behind `http.CrossOriginProtection`: session cookies
  authenticate the API too, and browsers send cookies with requests other
  sites start. Pages also get `web.Headers` (CSP, no referrer, no caching).
- A page that needs someone signed in starts with `RequireMe(w, r, back)`;
  `back` is where a form post returns after signing in. After a change
  works, redirect with `?done=<what>` and show the fixed text `notices`
  holds for it: a link can't put its own words on the page. Show a secret
  (a new API key) in the response itself, never in an address.
- Signing in, signing up, setup, changing a password and password links are
  service methods only the pages (and `cmd/`) call, never RPCs. Being
  outside the protos, they are not in the RPC table: `TestSignInAccess` in
  accounts' `authz_test.go` covers them.

## CI

Pin GitHub Actions to a full commit hash, with the version in a comment.
