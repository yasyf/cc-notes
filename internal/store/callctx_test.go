package store_test

import (
	"testing"

	"github.com/yasyf/cc-notes/internal/gittest"
	"github.com/yasyf/cc-notes/internal/store"
)

func TestSessionPrecedence(t *testing.T) {
	gittest.ScrubEnv(t)
	t.Setenv("CC_NOTES_SESSION_ID", "daemon-sess")

	if got := store.Session(t.Context()); got != "daemon-sess" {
		t.Fatalf("Session(process env only) = %q, want %q", got, "daemon-sess")
	}

	ctxWithSession := store.WithSession(t.Context(), "call-sess")
	if got := store.Session(ctxWithSession); got != "call-sess" {
		t.Fatalf("Session(context.session_id over daemon env) = %q, want %q", got, "call-sess")
	}

	ctxWithEnv := store.WithCallEnv(ctxWithSession, map[string]string{"CC_NOTES_SESSION_ID": "explicit-env-sess"})
	if got := store.Session(ctxWithEnv); got != "explicit-env-sess" {
		t.Fatalf("Session(explicit call env over context.session_id) = %q, want %q", got, "explicit-env-sess")
	}

	ctxWithEmptyEnv := store.WithCallEnv(ctxWithSession, map[string]string{"CC_NOTES_SESSION_ID": ""})
	if got := store.Session(ctxWithEmptyEnv); got != "" {
		t.Fatalf("Session(explicit empty call env) = %q, want empty", got)
	}
}

func TestSessionCallEnvPi(t *testing.T) {
	gittest.ScrubEnv(t)

	ctxWithPiEnv := store.WithCallEnv(t.Context(), map[string]string{"PI_SESSION_ID": "pi-env-sess"})
	if got := store.Session(ctxWithPiEnv); got != "pi-env-sess" {
		t.Fatalf("Session(PI_SESSION_ID in call env) = %q, want %q", got, "pi-env-sess")
	}

	ctxWithSession := store.WithSession(ctxWithPiEnv, "call-sess")
	if got := store.Session(ctxWithSession); got != "call-sess" {
		t.Fatalf("Session(context.session_id over PI_SESSION_ID) = %q, want %q", got, "call-sess")
	}

	ctxWithClaudeAndPi := store.WithCallEnv(t.Context(), map[string]string{
		"CLAUDE_CODE_SESSION_ID": "claude-env-sess",
		"PI_SESSION_ID":          "pi-env-sess",
	})
	if got := store.Session(ctxWithClaudeAndPi); got != "claude-env-sess" {
		t.Fatalf("Session(CLAUDE_CODE_SESSION_ID over PI_SESSION_ID in call env) = %q, want %q", got, "claude-env-sess")
	}
}
