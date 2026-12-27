.PHONY: all generate lint test check-generated

all: generate lint test

# Regenerate Go code from proto/. Plugin versions are pinned in go.mod.
generate:
	buf format -w
	buf generate

lint:
	buf lint
	go vet ./...
	@test -z "$$(gofmt -l .)" || (echo "gofmt needed:"; gofmt -l .; exit 1)

test:
	go test -race ./...

# Fails if generated code is out of date with proto/.
check-generated: generate
	@git diff --exit-code -- gen proto || (echo "run 'make generate' and commit the result"; exit 1)
	@test -z "$$(git status --porcelain -- gen)" || (echo "untracked generated files; run 'make generate' and commit"; exit 1)
