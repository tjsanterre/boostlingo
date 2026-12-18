# Token-bucket rate limiter (PoC)

Standard library only. Limits live in `configs/limits.json`; the server refuses to start on an invalid file.

    go run ./cmd/server &
    for i in $(seq 12); do curl -s -o /dev/null -w "%{http_code}\n" -H 'Authorization: Bearer acme' localhost:8080/hello; done
    curl -si -X POST -H 'Authorization: Bearer acme' localhost:8080/expensive   # repeat 3x for a 429 + Retry-After
    curl -s localhost:8080/hello                                                  # anonymous, by IP
    curl -si -H 'Authorization: Bearer nobody' localhost:8080/hello               # 401

Orgs: `acme` (standard), `globex` (premium), `initech` (standard with overrides). Test: `go test -race ./...`
