package cli

import (
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/yasyf/cc-notes/internal/mcpserver"
	"github.com/yasyf/cc-notes/internal/version"
)

func newMCPCmd() *cobra.Command {
	var dir string
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Run the cc-notes MCP server over stdio",
		Long: "Serve the cc-notes tool surface to an MCP client (e.g. Claude Code) over\n" +
			"stdio. Each tool drives the same command as the CLI in-process, returning\n" +
			"the JSON DTO as the result.",
		Args: exactArgs(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if dir == "" {
				repo, _, err := namedRepo(cmd)
				if err != nil {
					return err
				}
				dir = repo
			}
			if dir != "" {
				abs, err := filepath.Abs(dir)
				if err != nil {
					return err
				}
				if err := os.Setenv(repoEnv, abs); err != nil {
					return err
				}
				dir = abs
			}
			return mcpserver.Serve(cmd.Context(), dir, mcpserver.Config{
				Version: version.String(),
				NewRoot: NewRootCmd,
				Label:   Label,
				Message: Message,
				Hint:    Hint,
			})
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", "project directory (default: --repo, then $CCN_REPO, then $CC_NOTES_PROJECT_DIR, then $CURSOR_PROJECT_DIR, then $PI_PROJECT_DIR, then $CLAUDE_PROJECT_DIR, then cwd)")
	return cmd
}
