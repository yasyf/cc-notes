package mcpserver

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yasyf/cc-notes/internal/gittest"
)

func TestResolveWorkdirPrecedence(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	wantCWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}

	cases := []struct {
		name string
		dir  string
		env  map[string]string
		want string
	}{
		{
			name: "explicit dir wins over all env vars",
			dir:  "/explicit",
			env: map[string]string{
				"CCN_REPO":             "/ccn",
				"CC_NOTES_PROJECT_DIR": "/ccnotes",
				"CURSOR_PROJECT_DIR":   "/cursor",
				"PI_PROJECT_DIR":       "/pi",
				"CLAUDE_PROJECT_DIR":   "/claude",
			},
			want: "/explicit",
		},
		{
			name: "CCN_REPO wins over project dir env vars",
			env: map[string]string{
				"CCN_REPO":             "/ccn",
				"CC_NOTES_PROJECT_DIR": "/ccnotes",
				"CURSOR_PROJECT_DIR":   "/cursor",
				"PI_PROJECT_DIR":       "/pi",
				"CLAUDE_PROJECT_DIR":   "/claude",
			},
			want: "/ccn",
		},
		{
			name: "CC_NOTES_PROJECT_DIR wins over Cursor, Pi and Claude",
			env: map[string]string{
				"CC_NOTES_PROJECT_DIR": "/ccnotes",
				"CURSOR_PROJECT_DIR":   "/cursor",
				"PI_PROJECT_DIR":       "/pi",
				"CLAUDE_PROJECT_DIR":   "/claude",
			},
			want: "/ccnotes",
		},
		{
			name: "CURSOR_PROJECT_DIR wins over Pi and Claude",
			env: map[string]string{
				"CURSOR_PROJECT_DIR": "/cursor",
				"PI_PROJECT_DIR":     "/pi",
				"CLAUDE_PROJECT_DIR": "/claude",
			},
			want: "/cursor",
		},
		{
			name: "PI_PROJECT_DIR wins over Claude",
			env: map[string]string{
				"PI_PROJECT_DIR":     "/pi",
				"CLAUDE_PROJECT_DIR": "/claude",
			},
			want: "/pi",
		},
		{
			name: "CLAUDE_PROJECT_DIR fallback",
			env: map[string]string{
				"CLAUDE_PROJECT_DIR": "/claude",
			},
			want: "/claude",
		},
		{
			name: "cwd fallback when none set",
			want: wantCWD,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gittest.ScrubEnv(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			got, err := resolveWorkdir(tc.dir)
			if err != nil {
				t.Fatalf("resolveWorkdir: %v", err)
			}
			if filepath.Clean(got) != filepath.Clean(tc.want) {
				t.Fatalf("resolveWorkdir = %q, want %q", got, tc.want)
			}
		})
	}
}
