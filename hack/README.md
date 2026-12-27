# hack/

This directory holds developer tooling for the project: templates and scripts
that support code generation, builds, and repository checks. Nothing here is
compiled into the controller binary. The Go toolchain ignores it because it
contains no Go packages.

## Contents

| File | Purpose | Used by |
|------|---------|---------|
| `boilerplate.go.txt` | License header template for Go files | `make generate` (passed to `controller-gen` as `headerFile`) |
| `check-copyright.sh` | Fails if any `.go` file lacks a copyright line | `make lint-copyright`, run as part of `make lint` |
| `kubeconform-retry.sh` | Runs kubeconform, retrying when a schema download fails | `make chart-schema`, `make controller-chart-check` |

## Why this directory exists

- **Kubebuilder convention.** `kubebuilder init` creates `hack/` and its
  boilerplate template. The `PROJECT` file and the scaffolding CLI expect it
  to stay where it is, so don't move or rename it.
- **Generated code needs a header.** `controller-gen` copies
  `hack/boilerplate.go.txt` into generated files such as
  `zz_generated.deepcopy.go`. The path is set in the `Makefile`, so
  renaming the file or directory breaks `make generate`.
- **Keeps tooling out of the Go packages.** Shell scripts and templates stay
  separate from `cmd/`, `api/`, and `internal/`, so they don't mix with code
  that gets built and tested.

## Editing rules

- Change the license header in `boilerplate.go.txt` only when the project's
  license changes. Generated files pick it up on the next `make generate`.
- Keep scripts runnable from the repository root and invoked through `make`
  targets, so CI and local runs behave the same way.
- Write scripts in `bash` with `set -euo pipefail`, and exit non-zero on
  failure so CI catches problems.
