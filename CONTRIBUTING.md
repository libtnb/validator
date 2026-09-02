# Contributing to validator

Thank you for your interest in contributing!

## Prerequisites

- Go 1.27 or later
- [golangci-lint](https://golangci-lint.run/) for the lint step

The root module has no third-party dependencies. `contrib/openapi` and
`contrib/gormrules` are separate modules that pin a published root version.

## Quick Start

```bash
# Clone the repository
git clone https://github.com/libtnb/validator.git
cd validator

# Build
go build ./...

# Formatting and static checks
test -z "$(gofmt -l .)"
go vet ./...
golangci-lint run ./...

# Run tests (the race run also covers the zero-allocation tests)
go test ./...
go test -race ./...

# Benchmarks (smoke run, as in CI)
go test -run '^$' -bench=. -benchmem ./...

# Fuzz the expression DSL (short runs, as in CI)
go test -run '^$' -fuzz=FuzzParse -fuzztime=30s .
go test -run '^$' -fuzz=FuzzSplitDive -fuzztime=30s ./internal/dsl/

# Run the demo program (the leading underscore hides it from ./...)
go run ./_examples
```

To work on a contrib module against the local root module, create a
temporary workspace (it is git-ignored) and test inside the module:

```bash
go work init . contrib/openapi
cd contrib/openapi && go vet ./... && go test -race ./...
```

## Development Workflow

1. Fork the repository
2. Create a feature branch: `git checkout -b feat/my-feature`
3. Make your changes
4. Add tests for new functionality; a new rule or filter needs table-driven
   tests in its `*_test.go` and an entry in the README catalog
5. Run `go test -race ./...` and `golangci-lint run ./...`
6. Commit with a descriptive message
7. Push and open a Pull Request

## Code Guidelines

- Follow [Effective Go](https://go.dev/doc/effective_go)
- Add doc comments to all exported symbols
- Write table-driven tests; tests exercise behavior only, never configuration
  or tooling files
- Keep the fast paths allocation-free: `TestValidZeroAlloc` and the
  `TestExprCompileAllocFree*` tests guard them
- Rules must be deterministic and safe for concurrent use; use
  `FallibleRule` for checks that can fail
- Do not change public API or behavior in a refactoring PR; a change in
  error text or message templates is user-visible and belongs in
  `CHANGELOG.md`

## Reporting Issues

Use [GitHub Issues](https://github.com/libtnb/validator/issues). Include:

- Go version (`go version`)
- OS and architecture
- Steps to reproduce (ideally the rule expression and input)
- Expected vs actual behavior
