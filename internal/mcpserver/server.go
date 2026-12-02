package mcpserver

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/yasyf/cc-notes/internal/store"
)

// Config injects the internal/cli seam the server drives, so this package does
// not import internal/cli (which imports this one to register the mcp command).
type Config struct {
	Version string
	NewRoot func() *cobra.Command
	Label   func(error) string
	// Message renders an error's body as the CLI does, trimming the notes-layer
	// "cc-notes: " prefix so it is not doubled under the Label.
	Message func(error) string
	// Hint renders the remediation an error carries beyond its message, so a tool
	// result carries the same way forward the CLI prints to stderr.
	Hint func(error) string
	// Store, when set, is the retained store every tool call runs against;
	// unset, each call opens the repository itself. The caller closes a supplied
	// retained owner after the server finishes.
	Store *store.Retained
	// Successor, when set, names the installed binary each call runs as a
	// subprocess instead of in-process, or "" while that binary is still the
	// one the server started as.
	Successor func() string
}

// New builds the MCP server with every tool table registered.
func New(cfg Config) *mcp.Server {
	srv := mcp.NewServer(
		&mcp.Implementation{Name: "cc-notes", Version: cfg.Version},
		&mcp.ServerOptions{Instructions: instructions},
	)
	b := &bridge{newRoot: cfg.NewRoot, label: cfg.Label, message: cfg.Message, hint: cfg.Hint, retained: cfg.Store, successor: cfg.Successor}
	ts := &toolset{srv: srv, props: map[string]toolProps{}}
	registerAll(ts, b)
	srv.AddReceivingMiddleware(didYouMeanMiddleware(ts.props), repoMiddleware())
	return srv
}

// registerAll installs every tool table onto ts, recording each tool's accepted
// properties for the did-you-mean middleware.
func registerAll(ts *toolset, b *bridge) {
	registerRepo(ts, b)
	registerNote(ts, b)
	registerDoc(ts, b)
	registerAnswer(ts, b)
	registerLedger(ts, b)
	registerLog(ts, b)
	registerPapercut(ts, b)
	registerTask(ts, b)
	registerPlanning(ts, b)
	registerRunbook(ts, b)
	registerLedger(ts, b)
	registerInvestigation(ts, b)
	registerPlan(ts, b)
}

// Serve resolves the project directory, chdirs once (per-call chdir would race
// concurrent tool calls), retains one store for every tool call, writes the
// liveness marker, and runs the server over stdio until ctx is cancelled — at
// which point the deferred marker cleanup runs. A project directory that opens
// no repository, such as a session rooted in $HOME, still serves: each call
// names its repository through the repo property or reports the open error, so
// the client never caches a failed connection. A signal-initiated stop is a
// clean shutdown, not a failure: the cancellation-induced transport error is
// suppressed so the process exits 0.
func Serve(ctx context.Context, dir string, cfg Config) error {
	workdir, err := resolveWorkdir(dir)
	if err != nil {
		return err
	}
	if err := os.Chdir(workdir); err != nil {
		return fmt.Errorf("chdir %s: %w", workdir, err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("working directory: %w", err)
	}
	if retained, err := store.Retain(ctx, cwd); err == nil {
		defer func() { _ = retained.Close() }()
		markerDir, err := liveMarkerDir(ctx, retained)
		if err != nil {
			return err
		}
		if err := WriteMarker(markerDir); err != nil {
			return err
		}
		defer RemoveMarker(markerDir)
		cfg.Store = retained
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if cfg.Successor, err = successor(self, os.Args[0]); err != nil {
		return err
	}
	err = New(cfg).Run(ctx, &mcp.StdioTransport{})
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// successor reports the binary arg0 resolves to once it is no longer self as
// this server started, so a server outliving an upgrade serves every call with
// the installed binary instead of refusing the store that binary now owns.
func successor(self, arg0 string) (func() string, error) {
	started, err := os.Stat(self)
	if err != nil {
		return nil, err
	}
	return func() string {
		installed, err := exec.LookPath(arg0)
		if err != nil {
			return ""
		}
		now, err := os.Stat(installed)
		if err != nil || os.SameFile(started, now) {
			return ""
		}
		return installed
	}, nil
}

func liveMarkerDir(ctx context.Context, retained *store.Retained) (string, error) {
	s, err := retained.Store(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = s.Close() }()
	return filepath.Join(s.CommonDir(), "cc-notes", "mcp"), nil
}

// resolveWorkdir picks the project directory: the --dir flag, then $CCN_REPO,
// $CC_NOTES_PROJECT_DIR, $CURSOR_PROJECT_DIR, $CLAUDE_PROJECT_DIR, and finally
// the current working directory.
func resolveWorkdir(dir string) (string, error) {
	if dir != "" {
		return dir, nil
	}
	for _, key := range []string{"CCN_REPO", "CC_NOTES_PROJECT_DIR", "CURSOR_PROJECT_DIR", "CLAUDE_PROJECT_DIR"} {
		if env := os.Getenv(key); env != "" {
			return env, nil
		}
	}
	return os.Getwd()
}
