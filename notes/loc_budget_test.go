package notes

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const maxTouchedPackageSourceLines = 50079

func TestSourceLineBudget(t *testing.T) {
	dirs := []string{
		filepath.Join("..", "internal", "store"),
		".",
		filepath.Join("..", "internal", "cli"),
		filepath.Join("..", "plugin", "capt-hook", "hooks"),
	}
	total := 0
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir(%s): %v", dir, err)
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			isGo := strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go")
			isPy := strings.HasSuffix(name, ".py")
			if !isGo && !isPy {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatalf("ReadFile(%s): %v", name, err)
			}
			lines := bytes.Count(data, []byte{'\n'})
			if len(data) > 0 && data[len(data)-1] != '\n' {
				lines++
			}
			total += lines
		}
	}
	if total > maxTouchedPackageSourceLines {
		t.Fatalf("touched packages source lines = %d, exceeds cap %d", total, maxTouchedPackageSourceLines)
	}
}
