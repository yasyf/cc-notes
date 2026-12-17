// Package mcpserver serves the cc-notes tool surface to an MCP client over
// stdio. Every tool drives the same cobra command tree as the CLI in-process:
// a handler builds argv, runs a fresh root against string buffers, and returns
// the JSON DTO on stdout (plus any stderr notices) as the tool result text.
// Validation is never re-implemented — the CLI owns it, and a typed error maps
// to an error result carrying the exit-class label.
package mcpserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/yasyf/cc-notes/internal/store"
)

type toolRunError struct {
	label   string
	message string
	hint    string
	err     error
}

func (e *toolRunError) Error() string {
	text := fmt.Sprintf("%s: %s", e.label, e.message)
	if e.hint != "" {
		text += "\n" + e.hint
	}
	return text
}

func (e *toolRunError) Unwrap() error { return e.err }

type bridge struct {
	newRoot func() *cobra.Command
	label   func(error) string
	message func(error) string
	hint    func(error) string

	retained    *store.Retained
	retainedFor func(context.Context, string) (*store.Retained, func())
	successor   func() string
}

type lineProgressWriter struct {
	buf     *bytes.Buffer
	pending []byte
	emit    ProgressFunc
}

func (w *lineProgressWriter) Write(p []byte) (int, error) {
	n, err := w.buf.Write(p)
	w.pending = append(w.pending, p[:n]...)
	for {
		idx := bytes.IndexByte(w.pending, '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimSpace(string(w.pending[:idx]))
		w.pending = w.pending[idx+1:]
		if line != "" {
			w.emit(Progress{
				Message: line,
				Content: []ContentBlock{{Type: "text", Text: line}},
			})
		}
	}
	return n, err
}

func (w *lineProgressWriter) Flush() {
	if line := strings.TrimSpace(string(w.pending)); line != "" {
		w.emit(Progress{
			Message: line,
			Content: []ContentBlock{{Type: "text", Text: line}},
		})
	}
	w.pending = nil
}

func (b *bridge) run(ctx context.Context, argv ...string) (*mcp.CallToolResult, any, error) {
	repo, hasRepo := repoFrom(ctx)
	if hasRepo {
		argv = append([]string{"--repo=" + repo}, argv...)
	}
	if b.successor != nil {
		if installed := b.successor(); installed != "" {
			return runInstalled(ctx, installed, argv)
		}
	}
	if b.retainedFor != nil {
		if targetDir := effectiveRepoDir(ctx, repo); targetDir != "" {
			if r, release := b.retainedFor(ctx, targetDir); r != nil {
				defer release()
				ctx = store.WithRetained(ctx, r)
			}
		}
	} else if b.retained != nil {
		ctx = store.WithRetained(ctx, b.retained)
	}
	ctx, scope := store.WithScope(ctx)
	defer func() { _ = scope.Close() }()
	root := b.newRoot()
	var out, errBuf bytes.Buffer
	var errWriter io.Writer = &errBuf
	var progressWriter *lineProgressWriter
	if fn, ok := progressFrom(ctx); ok {
		progressWriter = &lineProgressWriter{buf: &errBuf, emit: fn}
		errWriter = progressWriter
	}
	root.SetOut(&out)
	root.SetErr(errWriter)
	root.SetIn(bytes.NewReader(nil))
	root.SetArgs(argv)
	err := root.ExecuteContext(ctx)
	if progressWriter != nil {
		progressWriter.Flush()
	}
	if err != nil {
		return nil, nil, &toolRunError{
			label:   b.label(err),
			message: b.message(err),
			hint:    b.hint(err),
			err:     err,
		}
	}
	return toolResult(out.String(), errBuf.String()), nil, nil
}

func effectiveRepoDir(ctx context.Context, repo string) string {
	wd, hasWD := store.Workdir(ctx)
	target := repo
	if target == "" {
		if hasWD {
			target, _ = store.LookupCallEnv(ctx, "CCN_REPO")
		} else {
			target, _ = store.LookupEnv(ctx, "CCN_REPO")
		}
	}
	if target == "" {
		return wd
	}
	if !filepath.IsAbs(target) && hasWD {
		return filepath.Join(wd, target)
	}
	return target
}

func runInstalled(ctx context.Context, installed string, argv []string) (*mcp.CallToolResult, any, error) {
	cmd := exec.CommandContext(ctx, installed, argv...) //nolint:gosec
	if wd, ok := store.Workdir(ctx); ok {
		cmd.Dir = wd
	}
	callEnv := store.CallEnv(ctx)
	sessionID, hasSession := store.SessionOverride(ctx)
	if len(callEnv) > 0 || hasSession {
		env := append([]string(nil), os.Environ()...)
		if hasSession {
			if _, overridden := callEnv["CC_NOTES_SESSION"]; !overridden {
				env = append(env, "CC_NOTES_SESSION="+sessionID)
			}
		}
		for k, v := range callEnv {
			env = append(env, k+"="+v)
		}
		cmd.Env = env
	}
	var out, errBuf bytes.Buffer
	var errWriter io.Writer = &errBuf
	var progressWriter *lineProgressWriter
	if fn, ok := progressFrom(ctx); ok {
		progressWriter = &lineProgressWriter{buf: &errBuf, emit: fn}
		errWriter = progressWriter
	}
	cmd.Stdout, cmd.Stderr = &out, errWriter
	var exit *exec.ExitError
	err := cmd.Run()
	if progressWriter != nil {
		progressWriter.Flush()
	}
	switch {
	case errors.As(err, &exit):
		return nil, nil, errors.New(strings.TrimSpace(errBuf.String()))
	case err != nil:
		return nil, nil, err
	}
	return toolResult(out.String(), errBuf.String()), nil, nil
}

func toolResult(out, notices string) *mcp.CallToolResult {
	// The JSON DTO is the primary block so it stays parseable; stderr notices
	// (one-time git config installs, sync reports) ride as a separate block.
	contents := []mcp.Content{&mcp.TextContent{Text: strings.TrimRight(out, "\n")}}
	if notices = strings.TrimSpace(notices); notices != "" {
		contents = append(contents, &mcp.TextContent{Text: notices})
	}
	return &mcp.CallToolResult{Content: contents}
}

// argvFor assembles a command invocation: the fixed subcommand path, the built
// flags, then a "--" guard and the positional args. The guard keeps a positional
// that begins with "-" (a title, a markdown comment body) from being parsed as a
// flag; flag values themselves are safe unguarded, since pflag takes the token
// after "--flag" literally.
func argvFor(path []string, flags []string, positionals ...string) []string {
	argv := make([]string, 0, len(path)+len(flags)+1+len(positionals))
	argv = append(argv, path...)
	argv = append(argv, flags...)
	if len(positionals) > 0 {
		argv = append(argv, "--")
		argv = append(argv, positionals...)
	}
	return argv
}

// optStr appends flag value only when value is non-empty.
func optStr(argv []string, flag, value string) []string {
	if value != "" {
		return append(argv, flag, value)
	}
	return argv
}

// optRepeated appends flag once per value.
func optRepeated(argv []string, flag string, values []string) []string {
	for _, v := range values {
		argv = append(argv, flag, v)
	}
	return argv
}

// optBool appends the bare flag when set.
func optBool(argv []string, flag string, set bool) []string {
	if set {
		return append(argv, flag)
	}
	return argv
}

// optInt appends flag value only when the pointer is non-nil, so a caller that
// omits the field leaves the CLI default in force (0 is a valid value for
// several int flags).
func optInt(argv []string, flag string, value *int) []string {
	if value != nil {
		return append(argv, flag, strconv.Itoa(*value))
	}
	return argv
}
