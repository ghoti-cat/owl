# AGENTS.md

## Repository Overview

Owl is a single-binary, multi-camera local-storage Network Video Recorder (NVR) targeting Linux and macOS.

- **Backend**: Go 1.27 (`cmd/owl`, `internal/{config,store,auth,protocol,media,api}`, `web`), TOML configuration, SQLite (`modernc.org/sqlite` in WAL mode), pure-Go RTSP ingest/relay + fMP4 muxer + ONVIF/Tapo protocol clients, and `net/http` serving `/api/v1` and embedded frontend assets on a single port.
- **Frontend**: TypeScript, React 19, Material UI v6, and Vite (`frontend/`), supporting Light/Dark/System themes (centered on `#00b894` teal) and English/Simplified Chinese (`en`/`zh`) localization initialized from the browser locale.
- **Specification**: Read `docs/ARCHITECTURE.md` for design trade-offs, package layout, TOML configuration, SQLite schema, authentication invariants, and REST routes.

## Engineering Standards

- Keep the design simple, direct, and practical; build only what is needed for the specified behavior.
- Write idiomatic Go 1.27 code (`log/slog`, `context.Context`, `errors.Is`/`errors.AsType`, `slices`/`maps`, table-driven tests) that passes `go fix -diff ./...`.
- Write strict TypeScript and React code (`strict: true`, `noUncheckedIndexedAccess: true`, small functional components, explicit DTO types).
- Never commit real LAN camera IP addresses, real usernames, or real credentials in source files, configs, docs, or test fixtures. Use RFC 5737 (`192.0.2.x`) or `127.0.0.1` synthetic fixtures only.
- Enforce the local-admin invariant: at least one active (`disabled = 0`) local admin user must always exist.
- Never leak camera passwords or embedded RTSP/HTTP URL credentials in API responses or logs; always use `store.MaskURLCredentials`.
- Write crash-safe 15-minute fMP4 segments and flush/finalize active segments immediately on graceful shutdown.

## Language Policy

- Write all code, comments, documentation, commit messages, configuration comments, logs, plans, and subagent communications in English.
- Place English (`en`) and Simplified Chinese (`zh`) UI strings in `frontend/src/i18n/`.
- Reply to the user in chat using the user's language.

## Subagent Workflow

- Delegate separable exploration, implementation, testing, and review tasks across clean package boundaries (`internal/{config,store,auth}`, `internal/protocol/{onvif,tapo}`, `internal/media`, `internal/api` + `cmd/owl`, `frontend/`).
- Use the coordinator's model tier by default, or the specific model requested by the user.
- Provide concise English task briefs and require concise English completion reports listing changed files and verification results.

## Quality Commands

Run all relevant checks after every code edit and before every commit:

### Go Backend
- Format & modernize: `go fix ./...` and `gofmt -s -w .`
- Fix check: `go fix -diff ./...`
- Static check: `go vet ./...`
- Lint & duplication (`dupl`, `gocritic`, `revive`, `modernize`, `errorlint`): `golangci-lint run ./...`
- Dead code check: `deadcode -test ./...` (must produce empty output)
- Tests: `go test -race -v ./...`

### Frontend (`frontend/`)
- Format / check: `npm --prefix frontend run format` / `npm --prefix frontend run format:check`
- Type check: `npm --prefix frontend run typecheck`
- Lint (`eslint` + `typescript-eslint` + `sonarjs`): `npm --prefix frontend run lint`
- Dead code (`knip`): `npm --prefix frontend run deadcode`
- Duplication (`jscpd`): `npm --prefix frontend run dupl`
- Unit tests (`vitest`): `npm --prefix frontend test`
- Bundle build: `npm --prefix frontend run build`

### Unified Makefile
- Build single binary: `make build`
- Run full check suite: `make check`

## Testing Expectations

- Cover normal flows, boundary cases, and failure handling with deterministic tests using `t.TempDir()`, `httptest.Server`, localhost sockets, and the synthetic `mock://` camera source:
  - Last active local admin protection (`ErrLastAdmin`), OAuth2 PKCE + callback exchange, HMAC stream tokens, camera credential masking, recording retention selection, and interrupted segment recovery.
  - ONVIF WS-Discovery, WS-Security + HTTP Digest auth, PTZ, PullPoint motion events, and Tapo encrypted `securePassthrough` + legacy fallback.
  - fMP4 box validity, H.264/H.265 RTP depacketization, RTSP ingest + relay fan-out, segment rotation, immediate graceful-shutdown finalization, and snapshot coalescing.
  - REST API RBAC, SSE/MSE streaming, frontend i18n/theme/auth/camera/recording/last-admin workflows.

## Commits

- Use Conventional Commits in English (e.g., `docs: add owl architecture specification`, `feat(media): add pure-go rtsp ingest and fmp4 recorder`, `feat(web): add bilingual live wall and recordings console`).
