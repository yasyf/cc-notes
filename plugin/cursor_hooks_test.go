package plugin

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode"
)

func TestCursorHooksContract(t *testing.T) {
	raw, err := os.ReadFile("cursor-hooks.json")
	if err != nil {
		t.Fatalf("read cursor-hooks.json: %v", err)
	}
	if strings.Contains(string(raw), "CAPT_HOOK_PROVIDER") {
		t.Fatalf("cursor-hooks.json must not hardcode CAPT_HOOK_PROVIDER:\n%s", raw)
	}

	var cfg struct {
		Version int `json:"version"`
		Hooks   map[string][]struct {
			Type    string `json:"type"`
			Command string `json:"command"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("unmarshal cursor-hooks.json: %v", err)
	}
	if cfg.Version != 1 {
		t.Fatalf("version = %d, want 1", cfg.Version)
	}

	wantEvents := []string{
		"sessionStart",
		"sessionEnd",
		"preToolUse",
		"beforeShellExecution",
		"beforeMCPExecution",
		"postToolUse",
		"postToolUseFailure",
		"beforeSubmitPrompt",
		"preCompact",
	}
	slices.Sort(wantEvents)

	gotEvents := make([]string, 0, len(cfg.Hooks))
	for event := range cfg.Hooks {
		gotEvents = append(gotEvents, event)
	}
	slices.Sort(gotEvents)
	if !slices.Equal(gotEvents, wantEvents) {
		t.Fatalf("hook events = %v, want %v", gotEvents, wantEvents)
	}

	for event, entries := range cfg.Hooks {
		runes := []rune(event)
		if len(runes) == 0 || !unicode.IsLower(runes[0]) {
			t.Errorf("hook event %q must be camelCase", event)
		}
		if len(entries) == 0 {
			t.Errorf("hook event %q has no entries", event)
			continue
		}
		wantInvocation := "capt-hook run " + event
		for i, entry := range entries {
			if entry.Type != "command" {
				t.Errorf("%s[%d].type = %q, want %q", event, i, entry.Type, "command")
			}
			if !strings.Contains(entry.Command, wantInvocation) {
				t.Errorf("%s[%d].command = %q, want substring %q", event, i, entry.Command, wantInvocation)
			}
		}
	}
}
