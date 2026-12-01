# Contributing to PhantomRelay

Contributions are welcome! Whether it's adding a new cloud provider, improving TUN routing, refining the desktop UI, or fixing bugs, thank you for helping improve PhantomRelay.

## Development Setup

### Prerequisites
- Go `1.21+`
- Node.js `20+` & `npm`
- Rust (`cargo`) — optional, only needed for Tauri desktop builds

### Running Locally

```bash
# Terminal 1: Start Go backend (API + Mixed Proxy Gateway)
go run -tags with_gvisor ./cmd/phantomrelay --no-browser

# Terminal 2: Start Vite React dev server (hot reload)
cd web
npm install
npm run dev
```

### Running Tests & Checks

```bash
# Run Go unit & end-to-end sing-box gateway tests
make test

# Type-check & build React frontend
cd web && npm run build

# Build standalone binary
make build
```

## Adding a New Cloud Provider

Cloud providers live in `internal/cloud/` and implement `cloud.Provider` (see `internal/cloud/provider.go`):

1. Add the provider constant in `internal/model/model.go` and `web/src/types/api.ts`.
2. Implement `cloud.Provider` (and optionally `cloud.AccountChecker`, `cloud.RegionLister`, `cloud.SpotChecker`) in `internal/cloud/<provider>.go` using pure-Go stdlib HTTP signing (avoid heavy third-party cloud SDK dependencies).
3. Register the provider in `cmd/phantomrelay/main.go` and add a short name in `internal/pool/reconciler.go` (`shortProvider`).
4. Add unit tests with an `httptest.Server` mock (see `internal/cloud/aws_test.go` as a reference).
5. Add localized labels and defaults in `web/src/lib/i18n.ts`, `web/src/components/AccountsView.tsx`, and `web/src/components/LiveAuditView.tsx`.

## Pull Request Guidelines

- Keep PRs focused and well-scoped.
- Ensure `make test` and `cd web && npm run build` pass before opening a PR.
- Never include real AK/SK credentials, personal IPs, or `.db` files.
