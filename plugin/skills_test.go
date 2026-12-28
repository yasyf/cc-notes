package plugin

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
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

func TestPiManifest(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pkg struct {
		Name     string   `json:"name"`
		Keywords []string `json:"keywords"`
		Pi       struct {
			Extensions []string `json:"extensions"`
			Skills     []string `json:"skills"`
		} `json:"pi"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil {
		t.Fatal(err)
	}
	if pkg.Name != "cc-notes" {
		t.Errorf("package.json name = %q, want %q", pkg.Name, "cc-notes")
	}
	if !slices.Contains(pkg.Keywords, "pi-package") {
		t.Errorf("package.json keywords = %v, want pi-package", pkg.Keywords)
	}
	if len(pkg.Pi.Extensions) != 0 {
		t.Errorf("package.json pi.extensions = %v, want empty", pkg.Pi.Extensions)
	}
	if len(pkg.Pi.Skills) == 0 {
		t.Fatal("package.json pi.skills is empty")
	}
	var found []string
	for _, entry := range pkg.Pi.Skills {
		root := filepath.Join("..", entry)
		entries, err := os.ReadDir(root)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range entries {
			if !d.IsDir() {
				continue
			}
			skillFile := filepath.Join(root, d.Name(), "SKILL.md")
			if _, err := os.Stat(skillFile); err == nil {
				found = append(found, d.Name())
			}
		}
	}
	slices.Sort(found)
	want := []string{"papercut-triage", "using-cc-notes"}
	if !slices.Equal(found, want) {
		t.Fatalf("pi.skills discovered %v, want %v", found, want)
	}
	forbidden := []string{
		"AskUserQuestion",
		"AskQuestion",
		"ExitPlanMode",
		"TaskCreate",
		"TodoWrite",
		"mcp__plugin_cc-notes_cc-notes__",
		"MCP:cc-notes:",
		"user-cc-notes-",
	}
	if err := filepath.WalkDir("skills", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(path) != ".md" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(data)
		for _, token := range forbidden {
			if strings.Contains(text, token) {
				t.Errorf("%s contains host-specific token %q", path, token)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func countLines(t *testing.T, path string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	n := bytes.Count(raw, []byte{'\n'})
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		n++
	}
	return n
}

func TestPackageLineBudget(t *testing.T) {
	const maxLines = 6099
	total := countLines(t, filepath.Join("..", "package.json"))
	if err := filepath.WalkDir("skills", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(path) != ".md" {
			return nil
		}
		total += countLines(t, path)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if total > maxLines {
		t.Errorf("pi package and skills = %d lines, want <= %d", total, maxLines)
	}
}
