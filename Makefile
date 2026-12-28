# bash with pipefail, so a failing command in a pipe fails the recipe.
SHELL := bash
.SHELLFLAGS := -eo pipefail -c

.PHONY: all generate lint api-lint test check-generated run

all: generate lint test

# Regenerate Go code from proto/. Plugin versions are pinned in go.mod.
generate:
	buf format -w
	buf generate

lint: api-lint
	buf lint
	go vet ./...
	@test -z "$$(gofmt -l .)" || (echo "gofmt needed:"; gofmt -l .; exit 1)

# Checks proto/ against Google's API design guide (aip.dev). The linter is
# pinned in tools/go.mod. Rules we depart from everywhere are listed in
# api-linter.yaml; rules broken in one place are disabled there, with a reason.
api-lint:
	buf build --as-file-descriptor-set -o - | (cd proto && \
		go tool -modfile=../tools/go.mod api-linter --config ../api-linter.yaml \
		--set-exit-status --skip-compilation --descriptor-set-in /dev/stdin \
		--output-format github $$(find . -name '*.proto' | sed 's|^\./||' | sort))

test:
	go test -race ./...

# Fails if generated code is out of date with proto/.
check-generated: generate
	@git diff --exit-code -- gen proto || (echo "run 'make generate' and commit the result"; exit 1)
	@test -z "$$(git status --porcelain -- gen)" || (echo "untracked generated files; run 'make generate' and commit"; exit 1)

# Runs pm-server with the settings in .env, if there is one (see
# .env.example). The server itself never reads .env, so it behaves the same
# wherever it starts.
run:
	set -a; if [ -f .env ]; then . ./.env; fi; set +a; go run ./apps/pm/cmd/pm-server
