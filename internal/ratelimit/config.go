package ratelimit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Limit's fields are pointers so a missing value can be told apart from zero.
type Limit struct {
	RatePerMin *float64 `json:"rate_per_min"`
	Burst      *int     `json:"burst"`
}

type OrgConfig struct {
	Tier      string           `json:"tier"`
	Limit     *Limit           `json:"limit"`
	Endpoints map[string]Limit `json:"endpoints"`
}

type Config struct {
	Tiers     map[string]Limit            `json:"tiers"`
	Anonymous Limit                       `json:"anonymous"`
	Methods   map[string]map[string]Limit `json:"methods"`
	Endpoints map[string]map[string]Limit `json:"endpoints"`
	Orgs      map[string]OrgConfig        `json:"orgs"`
}

func (l Limit) check(path string) error {
	if l.RatePerMin == nil {
		return fmt.Errorf("%s.rate_per_min: required", path)
	}
	if l.Burst == nil {
		return fmt.Errorf("%s.burst: required", path)
	}
	if *l.RatePerMin <= 0 {
		return fmt.Errorf("%s.rate_per_min: must be > 0", path)
	}
	if *l.Burst < 1 {
		return fmt.Errorf("%s.burst: must be >= 1", path)
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

var httpMethods = []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}

// checkTiers requires a valid limit for every tier and no others.
func (c *Config) checkTiers(path string, byTier map[string]Limit) error {
	for _, t := range sortedKeys(byTier) {
		if _, ok := c.Tiers[t]; !ok {
			return fmt.Errorf("%s.%s: unknown tier", path, t)
		}
	}
	for _, t := range sortedKeys(c.Tiers) {
		l, ok := byTier[t]
		if !ok {
			return fmt.Errorf("%s.%s: missing tier value", path, t)
		}
		if err := l.check(path + "." + t); err != nil {
			return err
		}
	}
	return nil
}

// ParseConfig returns the first error found, naming the offending config path.
func ParseConfig(data []byte, routes []string) (*Config, error) {
	var c Config
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	if _, ok := c.Tiers["standard"]; !ok {
		return nil, fmt.Errorf("tiers.standard: required (anonymous callers use it)")
	}
	for _, t := range sortedKeys(c.Tiers) {
		if err := c.Tiers[t].check("tiers." + t); err != nil {
			return nil, err
		}
	}
	if err := c.Anonymous.check("anonymous"); err != nil {
		return nil, err
	}
	for _, m := range sortedKeys(c.Methods) {
		if !slices.Contains(httpMethods, m) {
			return nil, fmt.Errorf("methods.%q: not an HTTP method", m)
		}
		if err := c.checkTiers(fmt.Sprintf("methods.%q", m), c.Methods[m]); err != nil {
			return nil, err
		}
	}
	for _, p := range sortedKeys(c.Endpoints) {
		if !slices.Contains(routes, p) {
			return nil, fmt.Errorf("endpoints.%q: pattern is not a registered route", p)
		}
		if err := c.checkTiers(fmt.Sprintf("endpoints.%q", p), c.Endpoints[p]); err != nil {
			return nil, err
		}
	}
	for _, name := range sortedKeys(c.Orgs) {
		o := c.Orgs[name]
		path := "orgs." + name
		if o.Tier == "" {
			return nil, fmt.Errorf("%s.tier: required", path)
		}
		if _, ok := c.Tiers[o.Tier]; !ok {
			return nil, fmt.Errorf("%s.tier: unknown tier %q", path, o.Tier)
		}
		if o.Limit != nil {
			if err := o.Limit.check(path + ".limit"); err != nil {
				return nil, err
			}
		}
		for _, p := range sortedKeys(o.Endpoints) {
			if _, ok := c.Endpoints[p]; !ok {
				return nil, fmt.Errorf("%s.endpoints.%q: not configured under top-level endpoints", path, p)
			}
			if err := o.Endpoints[p].check(fmt.Sprintf("%s.endpoints.%q", path, p)); err != nil {
				return nil, err
			}
		}
	}
	return &c, nil
}

// orgLimit and endpointLimit resolve an org; name "" means anonymous.
func (c *Config) orgLimit(name string) Limit {
	if name == "" {
		return c.Anonymous
	}
	o := c.Orgs[name]
	if o.Limit != nil {
		return *o.Limit
	}
	return c.Tiers[o.Tier]
}

// endpointLimit prefers an explicit endpoint entry, then the pattern's method default.
func (c *Config) endpointLimit(name, pattern string) (Limit, bool) {
	byTier, ok := c.Endpoints[pattern]
	if !ok {
		method, _, _ := strings.Cut(pattern, " ")
		if byTier, ok = c.Methods[method]; !ok {
			return Limit{}, false
		}
	}
	if name == "" {
		return byTier["standard"], true
	}
	o := c.Orgs[name]
	if l, ok := o.Endpoints[pattern]; ok {
		return l, true
	}
	return byTier[o.Tier], true
}
