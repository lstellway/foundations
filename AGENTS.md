# Agent instructions

Read `README.md` first. It explains the layers, the rules that separate them,
the layout and the API conventions. This file adds what you need to change the
code safely.

## Commands

```sh
make                   # generate, lint, test: run before calling work done
make generate          # after any change under proto/
go test ./apps/pm/...  # one app
go test -run TestName ./path/to/pkg
go run ./apps/pm/cmd/pm-server -db pm.db   # omit -db for an in-memory store
```

Requires Go (version in `go.mod`) and `buf`. The protoc plugins are pinned in
`go.mod`'s `tool` block; don't install them separately.

## Keep the layers apart

- Business rules (validation, defaults, etag checks, name assignment) belong in
  `internal/service`. Not in storage, not in a protocol adapter.
- The service returns `platform/errs` errors (`errs.New`, `errs.Wrap`). Never
  return protocol errors such as `*connect.Error` from it.
- Storage returns its sentinel errors (`storage.ErrNotFound`,
  `storage.ErrAlreadyExists`). The service turns them into `errs` codes.
- Adapters (`platform/connectx`, `platform/mcpx`, `internal/mcptools`, `cmd/`)
  only translate. If an adapter needs an `if` about the domain, that rule
  belongs in the service.
- Reuse the shared conventions in `platform/` instead of re-implementing them:
  `fieldmask` for Update methods, `pagination` for List, `rank` for manual
  ordering.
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
- Mark read-only methods `option idempotency_level = NO_SIDE_EFFECTS;`. This
  lets them be called with HTTP GET.

## Storage

- A new storage method needs, in this order: the interface in `storage.go`,
  cases in `storagetest`, and an implementation in every store (`memory`,
  `sqlite`). Each store's tests run the shared suite.
- Stores must not alias messages. Clone what you save and what you return
  (`proto.CloneOf`).
- Work that must succeed or fail together goes in `Store.Atomic`. Inside it, use
  the `Store` passed to the callback, not the outer one.
- SQLite migrations are numbered files in `sqlite/migrations/`, applied in
  order. Never edit one that has been committed; add a new file. Tables are
  `STRICT`, and times are stored as Unix nanoseconds.
- Keep the build free of cgo. That's why the SQLite driver is `modernc.org/sqlite`.

## Tests

- Service tests use the memory store and set `s.now` to a fixed clock.
- Compare proto messages with `cmp.Diff(want, got, protocmp.Transform())`.
- `apps/pm/cmd/pm-server/main_test.go` calls one service over Connect, gRPC and
  MCP. When you add a service, extend it so every protocol is covered.
- Run the race detector (`make test` does).

## MCP tools

Expose a method to agents by registering it in `internal/mcptools` with a clear
description. Set `ReadOnlyHint` on reads and `DestructiveHint` on deletes.
Input and output schemas are built from the proto messages. Proto comments
don't reach them, so the tool description must explain anything an agent
needs to know about the fields.

## CI

Pin GitHub Actions to a full commit hash, with the version in a comment.
