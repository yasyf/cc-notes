package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/yasyf/cc-notes/internal/mcpserver"
	"github.com/yasyf/cc-notes/internal/toolserver"
	"github.com/yasyf/cc-notes/internal/version"
)

func defaultToolsDir() (string, error) {
	if dir := os.Getenv(toolserver.ToolsDirEnv); dir != "" {
		return filepath.Clean(dir), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".local", "state", "agent-core", "tools"), nil
}

func newServeCmd() *cobra.Command {
	var socketPath, toolsDir string
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the long-lived cc-notes tool protocol daemon over a Unix socket",
		Long: "Serve the cc-notes tool surface over a local Unix domain socket using\n" +
			"Agent Core Protocol v1 (hello, health.ping, tools.list, tools.call,\n" +
			"tools.progress, tools.cancel, tools.changed). One daemon serves all\n" +
			"sessions and repositories on the machine, resolving each call against\n" +
			"context.cwd.",
		Args: exactArgs(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("repo") {
				return &UsageError{Err: errors.New("cc-notes serve does not accept --repo")}
			}
			writePointer := socketPath != "" && cmd.Flags().Changed("tools-dir")
			if socketPath == "" && toolsDir == "" {
				var err error
				toolsDir, err = defaultToolsDir()
				if err != nil {
					return err
				}
			}
			return toolserver.ServeUDS(cmd.Context(), mcpserver.Config{
				Version: version.String(),
				NewRoot: NewRootCmd,
				Label:   Label,
				Message: Message,
				Hint:    Hint,
			}, toolserver.ListenOptions{
				Name:         "cc-notes",
				Version:      version.String(),
				SocketPath:   socketPath,
				ToolsDir:     toolsDir,
				WritePointer: writePointer,
			})
		},
	}
	cmd.Flags().StringVar(&socketPath, "socket", "", "Unix domain socket path (default: <tools-dir>/cc-notes.sock)")
	cmd.Flags().StringVar(&toolsDir, "tools-dir", "", "agent-core tools discovery directory (default: $AGENT_CORE_TOOLS_DIR or ~/.local/state/agent-core/tools)")
	return cmd
}
