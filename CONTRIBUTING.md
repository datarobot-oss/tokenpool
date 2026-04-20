# Contributing

Thanks for your interest in contributing to `tokenpool`.

## Getting started

1. Fork the repository and create a topic branch from `main`.
2. Install Go 1.24+, Docker, `kind`, `kubectl`, `helm`, and `tilt`.
3. Bring up the local Kind environment:

   ```bash
   make kind-up
   make kind-tilt
   ```

4. Run the test suite before opening a pull request:

   ```bash
   make test
   make helm-lint
   ```

## Code style

- Go: `gofmt`, `go vet`. Keep packages under `internal/` unless an external consumer needs them.
- YAML: 2-space indent, kept under 100 columns where practical.
- Commits: conventional style (`feat:`, `fix:`, `docs:` ...) is preferred but not enforced.

## Developer Certificate of Origin

All commits must be signed off:

```
git commit -s -m "your message"
```

This adds a `Signed-off-by` line certifying that you have the right to submit the contribution
under the project's license.

## Reporting bugs

Open an issue with:

- A minimal reproducer (`TokenPool` / `TokenEntitlement` YAML and a summary of observed vs.
  expected behavior).
- `kubectl` version, Kubernetes version, and controller image tag.
- Controller logs: `kubectl -n tokenpool-system logs deploy/tokenpool-controller`.

## Proposing larger changes

For non-trivial changes (new CRD fields, breaking API changes, new components), open an issue first
so we can agree on shape before code review.
