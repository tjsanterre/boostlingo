# Token-bucket rate limiter (PoC)

A Go `net/http` middleware that rate-limits requests per organization and per endpoint, driven by a JSON file. Standard library only. It is a proof of concept: **not safe to expose publicly** (see [Known limits](#known-limits)).

Full requirements and decisions: [`docs/spec.md`](docs/spec.md).

## Try it (about 1 minute)

Needs Go 1.22+ (method-qualified `ServeMux` patterns). From the repo root:

    go run ./cmd/server &

Each command below shows what you should see.

    # 10 x 200, then 2 x 429: GET /hello allows a burst of 10 for standard orgs
    for i in $(seq 12); do curl -s -o /dev/null -w "%{http_code}\n" -H 'Authorization: Bearer acme' localhost:8080/hello; done

    # 2 x 200, then 429 with a Retry-After header: POST /expensive allows a burst of 2
    for i in 1 2 3; do curl -si -X POST -H 'Authorization: Bearer acme' localhost:8080/expensive | head -1; done

    # 200: no header means anonymous, limited by client IP
    curl -s localhost:8080/hello

    # 401: unknown org
    curl -si -H 'Authorization: Bearer nobody' localhost:8080/hello

Stop the server with `kill %1` (it shuts down gracefully on SIGINT/SIGTERM). Tests: `make test` (runs `go test -race ./...`).

## What a client sees

| Situation | Response |
|---|---|
| Under the limit | The normal handler response |
| No `Authorization` header | Served as anonymous, limited by IP |
| Unknown org, or header not exactly `Bearer <org>` | `401`, checked before any rate limiting |
| Over a limit | `429`, `Retry-After: N` (whole seconds, at least 1), JSON body below |

    {"error": "rate limit exceeded", "scope": "endpoint", "retry_after": 12}

`scope` is `endpoint` or `org`: which bucket blocked the request. If both were empty it names the one with the longer wait, so waiting `retry_after` seconds is enough to get through.

There are no `X-RateLimit-*` headers.

## How a request is decided

1. **Identify the caller.** `Authorization: Bearer <org-name>` is the whole credential. With no header, the caller is the remote IP. `X-Forwarded-For` is ignored on purpose, because callers could forge it to dodge the limit.
2. **Pick two buckets.** One org-wide bucket (anonymous callers use the `anonymous` limit). Plus one bucket for that caller on that endpoint, if the endpoint has an entry under `endpoints`, or else a default for its HTTP method under `methods`. Endpoints with neither are limited only by the org bucket.
3. **Allow only if both have a token,** then take one from each, atomically under a single lock. A rejected request takes nothing from either bucket.

Buckets start full (capacity = `burst`) and refill continuously at `rate_per_min / 60` tokens per second. There are no fixed windows.

Anonymous callers use the `anonymous` limit for the org-wide bucket and the `standard` tier's limits for endpoints, so they cannot get around the protection on expensive endpoints.

## Configuration

Limits live in `configs/limits.json`. Pass another path as the first argument: `go run ./cmd/server path/to/limits.json`. The file is read once at startup, with no hot reload, so restart to apply changes.

The server **refuses to start** on an invalid file and names the bad path, for example `orgs.initech.tier: unknown tier "gold"`. Rules enforced:

- `tiers.standard` must exist.
- Every limit needs both `rate_per_min` (> 0) and `burst` (>= 1).
- `methods` is optional. It maps an HTTP method (`GET`, `POST`, ...) to a limit per tier, like `endpoints`, and must give a value for every tier. It is the default for any route with no `endpoints` entry, so writes can be stricter than reads. Each endpoint still gets its own bucket; routes do not share one. An `endpoints` entry always wins.
- Every entry under `endpoints` must be a route the server registers, and must give a value for every tier.
- Every org needs a known `tier`.
- An org's `endpoints` overrides must refer to an endpoint that is configured at the top level.
- Unknown JSON fields are rejected, so typos cannot silently do nothing.

Sample orgs in the shipped file:

| Org | Tier | Notes |
|---|---|---|
| `acme` | standard | 100/min, burst 20 overall |
| `globex` | premium | 500/min, burst 100 overall |
| `initech` | standard | Overall 200/min burst 40; `POST /expensive` 10/min burst 3 |

Sample limits, standard / premium: `POST /expensive` has an explicit entry (5 / 25 per min). `GET /hello` and `GET /search` use the `methods.GET` default (60 / 300 per min).

To add a route, register it in `cmd/server/main.go` (both `routes` and `newMux`). Config validation checks endpoint names against `routes`.

## Layout

    cmd/server/main.go                 example server: 3 endpoints, graceful shutdown
    internal/ratelimit/config.go       config parsing, validation, limit resolution
    internal/ratelimit/limiter.go      token buckets, the allow/deny decision
    internal/ratelimit/middleware.go   auth, caller identity, 401/429 responses
    internal/ratelimit/ratelimit_test.go
    configs/limits.json                sample limits

Tests drive the handler with `httptest` and a fake clock, so refill and `Retry-After` are checked without sleeping.

## Known limits

- **Auth is a stand-in.** The org name is the credential, so anyone can claim any org. This is deliberate, for testing the limiter only. There is no JWT or token issuing.
- **Memory grows without bound.** Idle buckets are never evicted, and each distinct anonymous IP adds some. Add TTL eviction before real use (marked with a `shortcut:` comment in `limiter.go`).
- **Single process only.** State is in memory, so it is lost on restart. It is not shared across instances.
- **Behind a proxy, all anonymous traffic looks like one IP,** because forwarded headers are ignored.
- **No hot reload, metrics or logging** of rejections.
- **Unmatched paths still use up an org token** (a 404 is counted against the org bucket). Not covered by tests.
