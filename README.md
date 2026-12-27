# foundations

Shared foundations for a family of Go applications, and the apps built on them.
The first app, `pm`, is a small project management service that serves as the pilot.

## Layers

Each app has three layers, and each layer can be understood and tested on its own:

```
Protocols   gRPC · gRPC-Web · HTTP/JSON (Connect) · MCP     thin adapters, no rules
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
5. **Apps never import each other.** Code under `apps/<app>/internal/` is private
   to that app (Go's compiler enforces this). Apps share code only through `platform/`.

## Layout

```
proto/pm/v1/                 API definition (buf)
gen/                         generated Go code, committed; run `make generate`
platform/                    shared by all apps
  errs/                      error model
  pagination/                page size and page token conventions
  fieldmask/                 update mask conventions
  rank/                      sort keys for lists people order by hand
  connectx/                  Connect adapter (gRPC, gRPC-Web, HTTP/JSON)
  mcpx/                      MCP adapter: API methods as MCP tools
apps/pm/
  cmd/pm-server/             wires the layers together and serves them
  internal/service/          API layer
  internal/storage/          storage interface
    storagetest/             conformance suite every implementation must pass
    memory/  sqlite/         implementations
  internal/mcptools/         which methods are MCP tools, and how they're described
```

## Develop

Requires Go and [buf](https://buf.build/docs/installation).

```sh
make            # generate, lint, test
go run ./apps/pm/cmd/pm-server -db pm.db
```

Try it:

```sh
# HTTP/JSON
curl -X POST localhost:8080/pm.v1.ProjectService/CreateProject \
  -H 'Content-Type: application/json' -d '{"project":{"displayName":"Roadmap"}}'
curl -X POST localhost:8080/pm.v1.IssueService/CreateIssue \
  -H 'Content-Type: application/json' \
  -d '{"parent":"projects/<id>","issue":{"title":"Draft plan","status":"STATUS_TODO"}}'

# gRPC
buf curl --protocol grpc --http2-prior-knowledge --schema proto \
  http://localhost:8080/pm.v1.ProjectService/ListProjects -d '{}'

# MCP (e.g. Claude Code)
claude mcp add --transport http pm http://localhost:8080/mcp
```

## Adding an API method

1. Define the RPC and its messages in `proto/`, then run `make generate`.
2. Implement it in the app's `internal/service` and add tests there.
3. If it needs new storage, add it to the storage interface, add a case to
   `storagetest`, and implement it in each store.
4. If agents should use it, register it in `internal/mcptools`.

gRPC and HTTP/JSON pick it up with no further changes.

## API conventions

These follow [Google's API design guides](https://google.aip.dev):

- Resources have names like `projects/{project}`, assigned by the server.
  Child resources extend their parent's name: `projects/{project}/issues/{issue}`.
- Standard methods: `Get`, `List`, `Create`, `Update`, `Delete`. Anything else
  is a custom method named for what it does, such as `MoveIssue`.
- `List` pages with `page_size` and an opaque `page_token`.
- `Update` takes an `update_mask` naming the fields to change.
- Every resource has an `etag`. Send it back on update or delete to fail with
  `aborted` instead of overwriting someone else's change.
- Deleting a resource that still has children fails with `failed_precondition`
  unless the request sets `force`, which deletes the children too.
