package clock

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestNoDirectWallClock enforces plan ch. 3: time.Now() and datetime.now()
// are only called inside the Clock implementations.
func TestNoDirectWallClock(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	goPat := regexp.MustCompile(`\btime\.(Now|Since|Until)\(`)
	pyPat := regexp.MustCompile(`\b(datetime\.(now|utcnow|today)\(|time\.time\(\)|date\.today\()`)
	allowed := map[string]bool{
		"internal/clock/clock.go":      true,
		"internal/clock/clock_test.go": true,
		"internal/clock/guard_test.go": true,
		"py/tbcommon/clock.py":         true,
	}
	var bad []string
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".venv", "node_modules", "run", "Prompts":
				return filepath.SkipDir
			}
			return nil
		}
		if allowed[rel] {
			return nil
		}
		var pat *regexp.Regexp
		switch {
		case strings.HasSuffix(p, ".go"):
			pat = goPat
		case strings.HasSuffix(p, ".py"):
			pat = pyPat
		default:
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(b), "\n") {
			if strings.Contains(line, "clock:allow") {
				continue
			}
			if pat.MatchString(line) {
				bad = append(bad, rel+":"+strconv.Itoa(i+1))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) > 0 {
		t.Fatalf("direct wall-clock reads outside clock (use Clock):\n%s", strings.Join(bad, "\n"))
	}
}
