package fulltext

import (
	"bufio"
	"io"
	"strings"
)

// Robots is a parsed robots.txt group for one user agent: longest match wins,
// Allow wins ties (RFC 9309). '*' and '$' wildcards are supported.
type Robots struct {
	rules []rule
}

type rule struct {
	allow bool
	path  string
}

// ParseRobots reads robots.txt and keeps the group that best matches agent
// (the product token of our User-Agent), falling back to '*'.
func ParseRobots(r io.Reader, agent string) *Robots {
	agent = strings.ToLower(agent)
	var (
		specific, star []rule
		hasSpecific    bool
		cur            []string // agents of the current group
		inRules        bool
	)
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		switch k {
		case "user-agent":
			if inRules {
				cur, inRules = nil, false
			}
			cur = append(cur, strings.ToLower(v))
		case "allow", "disallow":
			inRules = true
			if v == "" {
				continue // "Disallow:" with no path allows everything
			}
			ru := rule{allow: k == "allow", path: v}
			for _, a := range cur {
				switch {
				case a == "*":
					star = append(star, ru)
				case agent != "" && strings.Contains(agent, a):
					specific = append(specific, ru)
					hasSpecific = true
				}
			}
		}
	}
	if hasSpecific {
		return &Robots{rules: specific}
	}
	return &Robots{rules: star}
}

// Allowed reports whether path (with query) may be fetched.
func (r *Robots) Allowed(path string) bool {
	if r == nil {
		return true
	}
	best, allow := -1, true
	for _, ru := range r.rules {
		if n := matchLen(ru.path, path); n >= 0 && (n > best || (n == best && ru.allow)) {
			best, allow = n, ru.allow
		}
	}
	return allow
}

// matchLen returns the pattern length if pattern matches a prefix of path
// (or all of it when anchored with '$'), else -1.
func matchLen(pattern, path string) int {
	anchored := strings.HasSuffix(pattern, "$")
	p := strings.TrimSuffix(pattern, "$")
	if match(p, path, anchored) {
		return len(pattern)
	}
	return -1
}

func match(p, s string, anchored bool) bool {
	for len(p) > 0 {
		if p[0] == '*' {
			p = strings.TrimLeft(p, "*")
			if p == "" {
				return true
			}
			for i := 0; i <= len(s); i++ {
				if match(p, s[i:], anchored) {
					return true
				}
			}
			return false
		}
		if len(s) == 0 || p[0] != s[0] {
			return false
		}
		p, s = p[1:], s[1:]
	}
	return !anchored || s == ""
}
