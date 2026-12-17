//go:build darwin

package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/yasyf/cc-notes/internal/ccnhome"
	"github.com/yasyf/cc-notes/internal/toolserver"
	"github.com/yasyf/daemonkit/launchd"
)

func serveServiceAgent() (launchd.Agent, error) {
	executable, err := os.Executable()
	if err != nil {
		return launchd.Agent{}, fmt.Errorf("cc-notes service: resolve executable: %w", err)
	}
	program, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return launchd.Agent{}, fmt.Errorf("cc-notes service: resolve executable links: %w", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return launchd.Agent{}, fmt.Errorf("cc-notes service: resolve home directory: %w", err)
	}
	root, err := ccnhome.Root()
	if err != nil {
		return launchd.Agent{}, fmt.Errorf("cc-notes service: resolve cc-notes home: %w", err)
	}
	return toolserver.ServiceAgent(
		program,
		toolserver.DefaultSocketPath(home),
		filepath.Join(root, "serve.log"),
	)
}

func installServeService(ctx context.Context) error {
	agent, err := serveServiceAgent()
	if err != nil {
		return err
	}
	return toolserver.InstallService(ctx, agent)
}

func uninstallServeService(ctx context.Context) error {
	return toolserver.UninstallService(ctx)
}
