package fulltext

import (
	"strings"
	"testing"
)

const robotsTxt = `# comment
User-agent: Googlebot
Disallow: /

User-agent: *
Disallow: /search
Disallow: /private/
Allow: /private/public
Disallow: /*.pdf$
Disallow:

User-agent: tradingbot-research
User-agent: otherbot
Disallow: /news/premium/
`

func TestRobots(t *testing.T) {
	star := ParseRobots(strings.NewReader(robotsTxt), "somebot")
	cases := map[string]bool{
		"/":                   true,
		"/news/1.html":        true,
		"/search?q=gold":      false,
		"/private/x":          false,
		"/private/public/1":   true,
		"/files/report.pdf":   false,
		"/files/report.pdf?x": true,
		"/news/premium/1":     true,
	}
	for p, want := range cases {
		if got := star.Allowed(p); got != want {
			t.Errorf("star %s: got %v want %v", p, got, want)
		}
	}
	own := ParseRobots(strings.NewReader(robotsTxt), agentToken("tradingbot-research/0.1"))
	if own.Allowed("/news/premium/1") || !own.Allowed("/search") {
		t.Error("specific group must replace *")
	}
	if !(&Robots{}).Allowed("/anything") || !(*Robots)(nil).Allowed("/x") {
		t.Error("empty robots allows all")
	}
}
