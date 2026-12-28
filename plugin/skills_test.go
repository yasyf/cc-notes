package plugin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillSizeBounds(t *testing.T) {
	ceilings := map[string]int{"papercut-triage": 3677, "using-cc-notes": 5003}
	paths, err := filepath.Glob("skills/*/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != len(ceilings) {
		t.Fatalf("skills = %v, want one ceiling each in %v", paths, ceilings)
	}
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if limit := ceilings[filepath.Base(filepath.Dir(p))]; len(raw) > limit {
			t.Errorf("%s = %d bytes, want <= %d", p, len(raw), limit)
		}
		_, rest, _ := strings.Cut(string(raw), "\ndescription: >-\n")
		var desc []string
		for line := range strings.SplitSeq(rest, "\n") {
			if !strings.HasPrefix(line, "  ") {
				break
			}
			desc = append(desc, strings.TrimSpace(line))
		}
		if n := len(strings.Join(desc, " ")); n == 0 || n > 300 {
			t.Errorf("%s description = %d bytes, want 1..300", p, n)
		}
	}
}
