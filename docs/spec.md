# Rate-Limiting Middleware (Token Bucket) – Proof of Concept

Triage: `ready-for-agent`

## Problem Statement

An API operator needs to protect a small HTTP service from overuse. Different customers (organizations) pay for different service levels, some endpoints are far more expensive than others, and unauthenticated callers must not be able to consume unlimited capacity. Today there is no way to express "organization X may make N requests per minute overall and M per minute to the expensive endpoint", and no standard, machine-readable way to tell a throttled client when to retry. The operator wants a working proof of concept, standard library only, that demonstrates the approach end to end.

## Solution

A Go `net/http` middleware that enforces token-bucket rate limits per organization and per endpoint, driven by a JSON configuration file loaded at startup. Callers identify themselves with `Authorization: Bearer <org-name>`; callers with no header are limited by IP address under a small anonymous allowance. When any limit is hit, the service responds `429 Too Many Requests` with a `Retry-After` header and a small JSON body saying which limit was hit. A tiny example server with three endpoints of differing cost demonstrates the behavior, and can be exercised with `curl`.

## User Stories

1. As an API operator, I want rate limits defined in a JSON file, so that I can change limits without touching code.
2. As an API operator, I want the service to refuse to start when the config is invalid, so that typos never silently produce wrong limits in production.
3. As an API operator, I want startup errors to name the exact offending config path (for example `orgs.initech.tier: unknown tier "gold"`), so that I can fix the file quickly.
4. As an API operator, I want an org that references an undefined tier to be rejected at startup, so that no org runs with undefined limits.
5. As an API operator, I want an org with no tier to be rejected at startup, so that every org has a defined service level.
6. As an API operator, I want an endpoint pattern in the config that the server does not register to be rejected at startup, so that renamed or misspelled routes are caught.
7. As an API operator, I want an endpoint entry missing a tier value to be rejected at startup, so that no tier is left unlimited on an endpoint by accident.
8. As an API operator, I want limits with `rate_per_min <= 0` or `burst < 1` rejected at startup, so that a limit can never be unusable or accidentally unbounded.
9. As an API operator, I want two tiers, `standard` (100 requests/min) and `premium` (500 requests/min), so that I can offer different service levels.
10. As an API operator, I want to assign each named organization to a tier in config, so that moving an org between tiers is a one-line change.
11. As an API operator, I want to override a single org's overall limit, so that I can grant or restrict a specific customer without creating a new tier.
12. As an API operator, I want to override a single org's limit on a single endpoint, so that I can tune one customer's access to an expensive operation.
13. As an API operator, I want endpoint limits to differ by tier, so that premium orgs get proportionally more of expensive endpoints.
14. As an API operator, I want endpoints with no config entry to be limited only by the org bucket, so that I only configure the endpoints that need special treatment.
15. As an API operator, I want each org to have its own bucket per endpoint, so that one org hammering an expensive endpoint cannot starve other orgs.
16. As an API operator, I want a request to be allowed only if both the endpoint bucket and the org bucket have a token, so that neither limit can be bypassed through the other.
17. As an API operator, I want a rejected request to consume no tokens from either bucket, so that a throttled client is not penalized twice and cannot drain a bucket it was denied from.
18. As an API operator, I want both buckets consumed atomically when a request is allowed, so that concurrent requests cannot make the two buckets drift apart.
19. As an API operator, I want limits expressed as requests per minute plus an explicit burst size, so that sustained rate and burst tolerance are tuned independently.
20. As an API operator, I want buckets to start full, so that a new client's first requests are not throttled.
21. As an API operator, I want unauthenticated requests limited by client IP under a separate `anonymous` limit, so that anonymous traffic cannot consume an organization's capacity or unlimited capacity.
22. As an API operator, I want anonymous requests to also face the `standard` endpoint limits, so that anonymous callers cannot bypass expensive-endpoint protection.
23. As an API operator, I want `X-Forwarded-For` ignored for identifying anonymous clients, so that callers cannot evade the limit by forging a header.
24. As an API client developer, I want to authenticate with `Authorization: Bearer <org-name>`, so that I can call the API without obtaining or refreshing tokens.
25. As an API client developer, I want a request with an unknown org name to receive `401 Unauthorized`, so that a typo in my credential fails loudly instead of silently using default limits.
26. As an API client developer, I want a malformed `Authorization` header to receive `401 Unauthorized`, so that I notice broken client code immediately.
27. As an API client developer, I want a request with no `Authorization` header to be served under the anonymous allowance, so that I can try public endpoints without credentials.
28. As an API client developer, I want a throttled request to get `429 Too Many Requests`, so that my client recognizes rate limiting using the standard status.
29. As an API client developer, I want a `Retry-After` header in whole seconds on every 429, so that I know exactly how long to wait before retrying.
30. As an API client developer, I want `Retry-After` to be at least 1 second, so that I never retry immediately and get throttled again.
31. As an API client developer, I want `Retry-After` to be the longer of the two waits when both the endpoint and org buckets are empty, so that waiting the stated time actually lets my request through.
32. As an API client developer, I want the 429 body to be JSON with `error`, `scope` and `retry_after`, so that my client can log or display why it was throttled.
33. As an API client developer, I want `scope` to say whether the endpoint or the org limit blocked me, so that I know whether to slow down on one endpoint or overall.
34. As an API client developer, I want tokens to refill continuously over time, so that I can resume at my sustained rate without waiting for a fixed window boundary.
35. As an API client developer, I want requests within my burst allowance to succeed immediately, so that short spikes of legitimate traffic are not rejected.
36. As a developer evaluating the design, I want an example server with `GET /hello` (cheap), `GET /search` (medium) and `POST /expensive` (tight), so that I can see per-endpoint limits behave differently.
37. As a developer evaluating the design, I want a sample `limits.json` with standard, premium and overridden orgs, so that I can try every config feature right away.
38. As a developer evaluating the design, I want a short README with `curl` examples, so that I can trigger a 429 within a minute of cloning.
39. As a developer evaluating the design, I want the project to use only the Go standard library, so that there is nothing to install and the mechanism is easy to read.
40. As a test author, I want the clock to be injectable, so that tests verify refill and `Retry-After` without sleeping.
41. As a maintainer, I want the missing bucket-eviction behavior marked with a one-line `shortcut:` comment, so that the known memory-growth limit is visible and easy to revisit.
42. As a maintainer, I want the limiter safe under concurrent requests, so that the PoC behaves correctly under parallel load.

## Implementation Decisions

**Modules**

- **Config**: loads the JSON file once at startup, with no hot reload. Provides validation as a function taking the config bytes and the list of registered route patterns, returning an error that names the offending path. Resolves an org (and tier, overrides) into effective limits.
- **Limiter**: owns token buckets and the check-then-consume decision. Fully deterministic given an injected clock (`func() time.Time`).
- **Middleware**: an `http.Handler` wrapper that authenticates, identifies the client, asks the limiter, and either forwards the request or writes the 429/401 response.
- **Example server**: wires config, middleware and three handlers onto a `ServeMux` using method-qualified patterns (`GET /hello`, `GET /search`, `POST /expensive`); the same pattern strings key the config's `endpoints`.

**Authentication**

- Scheme is `Authorization: Bearer <org-name>`; the org name is the credential. This is deliberately spoofable and is for testing and validation only.
- Known org: authenticated as that org. Unknown org or malformed header: `401`, evaluated before any rate-limit logic. No header: anonymous.
- Anonymous clients are keyed by the host portion of the connection's remote address. `X-Forwarded-For` and similar headers are ignored.
- There is no JWT, signing or token-issuing endpoint.

**Config schema** (top-level keys)

- `tiers`: map of tier name to a limit. Initial tiers are `standard` (100/min, burst 20) and `premium` (500/min, burst 100).
- `anonymous`: a limit (initially 20/min, burst 5).
- `endpoints`: map of `"METHOD /path"` pattern to a per-tier limit map. Every entry must define a value for every tier.
- `orgs`: map of org name to `{tier, limit?, endpoints?}`. `limit` replaces the tier's org-wide limit; `endpoints` entries replace the tier's limit for that endpoint only.
- A limit is `{rate_per_min, burst}`; both are required. `rate_per_min` must be greater than zero and `burst` at least 1. The refill rate is `rate_per_min / 60` tokens per second.
- Anonymous requests use the `anonymous` limit in place of an org bucket, and the `standard` tier's endpoint limits.
- Endpoints absent from `endpoints` are limited only by the org (or anonymous) bucket.

**Bucket semantics**

- Token bucket with float tokens and lazy refill computed from timestamps on each check; capacity equals `burst`; buckets start full.
- Bucket identity: one org-wide bucket per org (or per anonymous IP), and one bucket per (org-or-IP, endpoint pattern).
- A request is allowed only if both its endpoint bucket (when the endpoint is configured) and its org bucket have at least one token. Both are checked without consuming, then both are consumed together under a single lock, so a rejected request consumes nothing and the two buckets cannot drift.
- No eviction of idle buckets; marked with a one-line `shortcut:` comment (anonymous IPs make the map unbounded).

**429 response**

- Status `429`, header `Retry-After` in whole seconds, computed as `ceil((1 - tokens) / refill_rate)` with a minimum of 1. When both buckets are empty, the longer wait is used.
- Body: `{"error":"rate limit exceeded","scope":"endpoint|org","retry_after":N}`. When both are empty, `scope` names the bucket with the longer wait.
- No `X-RateLimit-*` headers.

**Layout and docs**

- A single Go module using only the standard library, with a sample limits file, tests, and a README of a few lines with `curl` examples.
- Code comments follow the repository owner's conventions: one-line whys only, no ticket references.

## Testing Decisions

**What makes a good test here:** test external behavior only: HTTP status codes, headers, response bodies, and the sequence of allowed and rejected requests over simulated time. Do not assert on bucket internals, map layout or lock structure, so the implementation can change without breaking tests.

**Seam 1: the HTTP handler (primary).** Build the middleware around the example mux from a config and a fake clock, then drive it with `httptest` requests carrying `Authorization` headers. This single seam covers:

- the bucket math: burst then rejection, refill after advancing the fake clock, `Retry-After` values, minimum of 1 second
- the two-bucket rule, including that a rejected request consumes nothing from either bucket
- `scope` selection and the longer-wait rule when both buckets are empty
- tier differences (standard vs premium), org-wide and per-endpoint overrides
- 401 for unknown org and malformed header
- anonymous requests keyed by IP, `X-Forwarded-For` ignored, and anonymous requests using standard endpoint limits
- isolation between orgs and between endpoints
- endpoints with no config entry limited only by the org bucket
- concurrent requests on one org (run with the race detector)

**Seam 2: config validation (thin).** A direct table-driven test of the validation function, because its failure mode (a startup error) cannot be observed through the handler. Cases cover: unknown tier, org with no tier, unregistered endpoint pattern, endpoint entry missing a tier value, `rate_per_min <= 0`, `burst < 1`, and a valid config. Assertions check that the error names the offending config path.

**No separate bucket unit tests.** Bucket behavior is exercised only through the handler with the fake clock.

**Prior art:** none; the repository is empty. Table-driven tests with `httptest` and an injected clock are idiomatic Go and set the pattern.

## Out of Scope

- JWT, signing, token issuance, expiry, or any real authentication or authorization.
- Hot reload of configuration.
- Eviction of idle buckets (known limit, marked with a `shortcut:` comment).
- Distributed or persistent rate limiting (multiple instances, Redis, etc.).
- `X-RateLimit-*` headers.
- Trusting proxy headers (`X-Forwarded-For`, `Forwarded`) for client IP.
- Metrics, logging infrastructure, admin endpoints, or a UI.
- Third-party dependencies, including `golang.org/x/time/rate`.

## Further Notes

- Go 1.27.1 is installed, so method-qualified `ServeMux` patterns are available without a router dependency.
- The sample burst values (about 20% of the per-minute rate for tiers, smaller for expensive endpoints) are chosen so a 429 is easy to trigger by hand with `curl`.
- Proposed sample endpoint limits (standard / premium): `GET /hello` 60/min burst 10 / 300/min burst 50; `GET /search` 30/min burst 5 / 150/min burst 25; `POST /expensive` 5/min burst 2 / 25/min burst 10.
- Proposed sample orgs: `acme` (standard), `globex` (premium), `initech` (standard, org-wide override 200/min burst 40, and `POST /expensive` override 10/min burst 3).
