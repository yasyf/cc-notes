## Go Style

Target Go 1.26+. Full rules live in STYLEGUIDE.md; the build/test loop:

- **Build**: `go build ./...` (pure Go, `CGO_ENABLED=0` for release binaries)
- **Test**: `go test -race -count=1 ./...`
- **Vet**: `go vet ./...` before every commit
- **Fuse variant**: `go build -tags fuse ./...` needs cgo + a FUSE implementation (fuse-t on macOS, fuse3 on Linux); the default build must stay pure Go.
- **Webui variant**: `go build -tags webui ./...` embeds `web/dist` into the binary; build it first with `cd web && npm ci && npm run build`. The default build compiles the stub instead and must stay pure Go and green with no node and no `dist/` present. CI builds `dist/` and compiles the webui variant; release binaries carry it.

**Comments are terse and used sparingly — the code documents itself** through names, types, and organization. The one exception is documentation-generation comments: godoc on exported types, funcs, and the package, each starting with the identifier's name (`// NewRootCmd builds …`); unexported helpers get none. Beyond godoc, comment only for TODOs, non-obvious workarounds, or disabled code — never to restate the signature.

@STYLEGUIDE.md

**Writing docs.** Use the `writing-docs` skill when authoring or revising user-facing docs and run `slop-cop check <file> --lang=markdown` before finishing.
