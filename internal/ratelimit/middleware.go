package ratelimit

import (
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
)

// Middleware rate-limits requests routed by mux; the matched mux pattern keys the endpoint config.
func Middleware(cfg *Config, lim *Limiter, mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		org, id := "", ""
		if h := r.Header.Get("Authorization"); h != "" {
			f := strings.Fields(h)
			if len(f) != 2 || f[0] != "Bearer" {
				http.Error(w, "malformed Authorization header", http.StatusUnauthorized)
				return
			}
			if _, ok := cfg.Orgs[f[1]]; !ok {
				http.Error(w, "unknown organization", http.StatusUnauthorized)
				return
			}
			org, id = f[1], "org:"+f[1]
		} else {
			// X-Forwarded-For is ignored: callers could forge it to dodge the limit.
			host, _, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil {
				host = r.RemoteAddr
			}
			id = "ip:" + host
		}

		orgSpec := spec{id, cfg.orgLimit(org)}
		var epSpec *spec
		_, pattern := mux.Handler(r)
		if l, ok := cfg.endpointLimit(org, pattern); ok {
			epSpec = &spec{id + "|" + pattern, l}
		}
		ok, scope, retry := lim.Allow(orgSpec, epSpec)
		if !ok {
			w.Header().Set("Retry-After", strconv.Itoa(retry))
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			json.NewEncoder(w).Encode(map[string]any{"error": "rate limit exceeded", "scope": scope, "retry_after": retry})
			return
		}
		mux.ServeHTTP(w, r)
	})
}
