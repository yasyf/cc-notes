//go:build darwin

package toolserver

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/yasyf/daemonkit"
	"github.com/yasyf/daemonkit/launchd"
)

const (
	ServiceLabel       = "com.yasyf.cc-notes.serve"
	serviceExitTimeout = 30 * time.Second
)

func DefaultSocketPath(home string) string {
	return filepath.Join(home, ".local", "state", "agent-core", "tools", "cc-notes.sock")
}

func ServiceAgent(program, socketPath, logPath string) (launchd.Agent, error) {
	if socketPath == "" || !filepath.IsAbs(socketPath) || filepath.Clean(socketPath) != socketPath {
		return launchd.Agent{}, fmt.Errorf("toolserver: socket path %q is not exact and absolute", socketPath)
	}
	agent := launchd.Agent{
		Label:         ServiceLabel,
		Program:       program,
		Args:          []string{"serve", "--socket", socketPath},
		LogPath:       logPath,
		Env:           map[string]string{"PATH": daemonkit.AgentPath},
		RestartPolicy: launchd.RestartAlways,
		ExitTimeOut:   serviceExitTimeout,
	}
	if _, err := agent.Plist(); err != nil {
		return launchd.Agent{}, err
	}
	return agent, nil
}

func InstallService(ctx context.Context, agent launchd.Agent) error {
	return launchd.Apply(ctx, launchctlRunner, agent)
}

func UninstallService(ctx context.Context) error {
	return launchd.Remove(ctx, launchctlRunner, ServiceLabel)
}

func launchctlRunner(ctx context.Context, path string, args ...string) (string, int, error) {
	out, err := exec.CommandContext(ctx, path, args...).CombinedOutput() //nolint:gosec
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return string(out), exit.ExitCode(), nil
	}
	if err != nil {
		return string(out), -1, err
	}
	return string(out), 0, nil
}
