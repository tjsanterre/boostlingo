package ratelimit

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time          { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

type rig struct {
	h   http.Handler
	clk *fakeClock
}

var routes = []string{"GET /hello", "GET /search", "POST /expensive"}

func newMux() *http.ServeMux {
	mux := http.NewServeMux()
	for _, p := range routes {
		mux.HandleFunc(p, func(http.ResponseWriter, *http.Request) {})
	}
	return mux
}

func newRig(t *testing.T, cfgJSON string) *rig {
	t.Helper()
	cfg, err := ParseConfig([]byte(cfgJSON), routes)
	if err != nil {
		t.Fatal(err)
	}
	clk := &fakeClock{t: time.Unix(1000, 0)}
	return &rig{Middleware(cfg, NewLimiter(clk.now), newMux()), clk}
}

func sampleRig(t *testing.T) *rig {
	b, err := os.ReadFile("../../configs/limits.json")
	if err != nil {
		t.Fatal(err)
	}
	return newRig(t, string(b))
}

func (g *rig) do(method, path, org, ip string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	if org != "" {
		r.Header.Set("Authorization", "Bearer "+org)
	}
	if ip != "" {
		r.RemoteAddr = ip + ":1234"
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	g.h.ServeHTTP(w, r)
	return w
}

func (g *rig) hit(org, path string) *httptest.ResponseRecorder {
	m := "GET"
	if path == "/expensive" {
		m = "POST"
	}
	return g.do(m, path, org, "")
}

func body(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func expectN(t *testing.T, g *rig, org, path string, n int, code int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if w := g.hit(org, path); w.Code != code {
			t.Fatalf("request %d to %s: got %d want %d", i+1, path, w.Code, code)
		}
	}
}

func TestBurstRejectRefill(t *testing.T) {
	g := sampleRig(t)
	expectN(t, g, "acme", "/hello", 10, 200)
	w := g.hit("acme", "/hello")
	if w.Code != 429 || w.Header().Get("Retry-After") != "1" {
		t.Fatalf("got %d retry %q", w.Code, w.Header().Get("Retry-After"))
	}
	b := body(t, w)
	if b["scope"] != "endpoint" || b["retry_after"] != float64(1) || b["error"] != "rate limit exceeded" {
		t.Fatalf("body %v", b)
	}
	g.clk.advance(time.Second)
	expectN(t, g, "acme", "/hello", 1, 200)
}

func TestRetryAfterFromRate(t *testing.T) {
	g := sampleRig(t)
	expectN(t, g, "acme", "/expensive", 2, 200)
	if w := g.hit("acme", "/expensive"); w.Header().Get("Retry-After") != "12" {
		t.Fatalf("retry %q", w.Header().Get("Retry-After"))
	}
	g.clk.advance(11 * time.Second)
	expectN(t, g, "acme", "/expensive", 1, 429)
	g.clk.advance(time.Second)
	expectN(t, g, "acme", "/expensive", 1, 200)
}

func TestTierAndOverrides(t *testing.T) {
	g := sampleRig(t)
	expectN(t, g, "globex", "/expensive", 10, 200)
	expectN(t, g, "globex", "/expensive", 1, 429)
	expectN(t, g, "initech", "/expensive", 3, 200)
	expectN(t, g, "initech", "/expensive", 1, 429)
	// initech org-wide burst is 40: 3 used above, 10 hello and 5 search leave plenty vs acme's 20
	expectN(t, g, "initech", "/hello", 10, 200)
}

func TestIsolation(t *testing.T) {
	g := sampleRig(t)
	expectN(t, g, "acme", "/hello", 10, 200)
	expectN(t, g, "acme", "/hello", 1, 429)
	expectN(t, g, "globex", "/hello", 1, 200)
	expectN(t, g, "acme", "/search", 1, 200)
}

const tmpl = `{"tiers":{"standard":{"rate_per_min":%s,"burst":%s},"premium":{"rate_per_min":100,"burst":20}},
"anonymous":{"rate_per_min":%s,"burst":%s},
"endpoints":{"GET /hello":{"standard":{"rate_per_min":%s,"burst":%s},"premium":{"rate_per_min":100,"burst":20}}},
"orgs":{"acme":{"tier":"standard"}}}`

func custom(t *testing.T, orgRate, orgBurst, anonRate, anonBurst, epRate, epBurst string) *rig {
	s := strings.NewReplacer("%s", "%s").Replace(tmpl)
	for _, v := range []string{orgRate, orgBurst, anonRate, anonBurst, epRate, epBurst} {
		s = strings.Replace(s, "%s", v, 1)
	}
	return newRig(t, s)
}

func TestOrgScopeAndUnconfiguredEndpoint(t *testing.T) {
	g := custom(t, "60", "20", "60", "5", "60", "10")
	expectN(t, g, "acme", "/search", 20, 200) // no endpoint config: only org bucket
	w := g.hit("acme", "/search")
	if w.Code != 429 || body(t, w)["scope"] != "org" {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

func TestRejectedConsumesNothing(t *testing.T) {
	g := custom(t, "60", "3", "60", "5", "1", "1")
	expectN(t, g, "acme", "/hello", 1, 200)
	expectN(t, g, "acme", "/hello", 5, 429) // would drain org if rejections consumed
	expectN(t, g, "acme", "/search", 2, 200)
	expectN(t, g, "acme", "/search", 1, 429)
}

func TestLongerWaitWins(t *testing.T) {
	g := custom(t, "1", "1", "60", "5", "60", "1") // org wait 60s, endpoint wait 1s
	expectN(t, g, "acme", "/hello", 1, 200)
	w := g.hit("acme", "/hello")
	b := body(t, w)
	if w.Header().Get("Retry-After") != "60" || b["scope"] != "org" {
		t.Fatalf("got %q %v", w.Header().Get("Retry-After"), b)
	}
}

func TestAuthErrors(t *testing.T) {
	g := sampleRig(t)
	expectN(t, g, "nobody", "/hello", 1, 401)
	for _, h := range []string{"acme", "Basic acme", "Bearer", "Bearer a b"} {
		if w := g.do("GET", "/hello", "", "", "Authorization", h); w.Code != 401 {
			t.Fatalf("%q: got %d", h, w.Code)
		}
	}
}

func TestAnonymous(t *testing.T) {
	g := sampleRig(t)
	for i := 0; i < 5; i++ {
		if w := g.do("GET", "/hello", "", "1.1.1.1", "X-Forwarded-For", "9.9.9.9"+string(rune('0'+i))); w.Code != 200 {
			t.Fatalf("anon %d: %d", i, w.Code)
		}
	}
	if w := g.do("GET", "/hello", "", "1.1.1.1", "X-Forwarded-For", "2.2.2.2"); w.Code != 429 {
		t.Fatalf("XFF must be ignored, got %d", w.Code)
	}
	if w := g.do("GET", "/hello", "", "2.2.2.2"); w.Code != 200 {
		t.Fatalf("other IP: %d", w.Code)
	}
	if w := g.hit("acme", "/hello"); w.Code != 200 {
		t.Fatalf("anon must not use org capacity: %d", w.Code)
	}
}

func TestAnonymousUsesStandardEndpointLimits(t *testing.T) {
	g := custom(t, "60", "20", "60", "50", "60", "10")
	for i := 0; i < 10; i++ {
		g.do("GET", "/hello", "", "1.1.1.1")
	}
	w := g.do("GET", "/hello", "", "1.1.1.1")
	if w.Code != 429 || body(t, w)["scope"] != "endpoint" {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

func TestConcurrentRequests(t *testing.T) {
	g := sampleRig(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if g.hit("acme", "/search").Code == 200 {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if ok != 10 {
		t.Fatalf("allowed %d, want burst 10", ok)
	}
}

func TestMethodDefaults(t *testing.T) {
	g := newRig(t, `{"tiers":{"standard":{"rate_per_min":600,"burst":50}},
"anonymous":{"rate_per_min":600,"burst":50},
"methods":{"GET":{"standard":{"rate_per_min":600,"burst":5}},"POST":{"standard":{"rate_per_min":60,"burst":1}}},
"endpoints":{"GET /hello":{"standard":{"rate_per_min":600,"burst":8}}},
"orgs":{"acme":{"tier":"standard"}}}`)
	expectN(t, g, "acme", "/hello", 8, 200) // explicit endpoint entry beats the GET default
	expectN(t, g, "acme", "/hello", 1, 429)
	expectN(t, g, "acme", "/search", 5, 200) // GET default, own bucket per endpoint
	expectN(t, g, "acme", "/search", 1, 429)
	expectN(t, g, "acme", "/expensive", 1, 200) // writes stricter
	expectN(t, g, "acme", "/expensive", 1, 429)
}

func TestParseConfig(t *testing.T) {
	const L = `{"rate_per_min":10,"burst":2}`
	mk := func(tiers, anon, eps, orgs string) string {
		return `{"tiers":` + tiers + `,"anonymous":` + anon + `,"endpoints":` + eps + `,"orgs":` + orgs + `}`
	}
	tiers := `{"standard":` + L + `}`
	cases := []struct{ name, cfg, want string }{
		{"valid", mk(tiers, L, `{"GET /hello":{"standard":`+L+`}}`, `{"a":{"tier":"standard"}}`), ""},
		{"unknown tier", mk(tiers, L, `{}`, `{"initech":{"tier":"gold"}}`), `orgs.initech.tier: unknown tier "gold"`},
		{"no tier", mk(tiers, L, `{}`, `{"a":{}}`), "orgs.a.tier"},
		{"unregistered", mk(tiers, L, `{"GET /nope":{"standard":`+L+`}}`, `{}`), `endpoints."GET /nope"`},
		{"missing tier value", mk(`{"standard":`+L+`,"premium":`+L+`}`, L, `{"GET /hello":{"standard":`+L+`}}`, `{}`), `endpoints."GET /hello".premium`},
		{"bad method", mk(tiers, L, `{}`, `{}`)[:len(mk(tiers, L, `{}`, `{}`))-1] + `,"methods":{"GETT":{"standard":` + L + `}}}`, `methods."GETT"`},
		{"method missing tier", mk(`{"standard":`+L+`,"premium":`+L+`}`, L, `{}`, `{}`)[:len(mk(`{"standard":`+L+`,"premium":`+L+`}`, L, `{}`, `{}`))-1] + `,"methods":{"POST":{"standard":` + L + `}}}`, `methods."POST".premium`},
		{"rate zero", mk(`{"standard":{"rate_per_min":0,"burst":2}}`, L, `{}`, `{}`), "tiers.standard.rate_per_min"},
		{"burst zero", mk(tiers, `{"rate_per_min":5,"burst":0}`, `{}`, `{}`), "anonymous.burst"},
		{"missing burst", mk(tiers, `{"rate_per_min":5}`, `{}`, `{}`), "anonymous.burst"},
		{"org override bad", mk(tiers, L, `{}`, `{"a":{"tier":"standard","limit":{"rate_per_min":-1,"burst":1}}}`), "orgs.a.limit.rate_per_min"},
	}
	for _, c := range cases {
		_, err := ParseConfig([]byte(c.cfg), routes)
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want containing %q", c.name, err, c.want)
		}
	}
}
