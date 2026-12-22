//go:build darwin

package toolserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yasyf/daemonkit"
	"github.com/yasyf/daemonkit/durable"
	"github.com/yasyf/daemonkit/launchd"
)

const (
	// ServiceLabel is the launchd job label for the cc-notes serve LaunchAgent.
	ServiceLabel = "com.yasyf.cc-notes.serve"

	serviceExitTimeout    = 30 * time.Second
	launchctlPath         = "/bin/launchctl"
	launchctlExitNoProc   = 3
	launchctlExitIO       = 5
	launchctlExitInProg   = 36
	launchctlExitAlready  = 37
	launchctlExitNotFound = 113

	bootoutPollInterval  = 50 * time.Millisecond
	bootoutWaitTimeout   = serviceExitTimeout + 5*time.Second
	bootstrapMaxAttempts = 5
	bootstrapRetryDelay  = 100 * time.Millisecond
	kickstartMaxAttempts = 3
	kickstartRetryDelay  = 200 * time.Millisecond
)

type serviceReconciler struct {
	run  launchd.Runner
	wait func(context.Context, time.Duration) error
	now  func() time.Time
}

// DefaultSocketPath returns the default per-user Unix domain socket path under home.
func DefaultSocketPath(home string) string {
	return filepath.Join(home, ".local", "state", "agent-core", "tools", "cc-notes.sock")
}

// ServiceAgent builds and validates the launchd agent definition for cc-notes serve.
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

// InstallService installs or updates the cc-notes serve LaunchAgent via launchctl.
func InstallService(ctx context.Context, agent launchd.Agent) error {
	r := serviceReconciler{
		run:  launchctlRunner,
		wait: waitRetry,
		now:  time.Now,
	}
	return r.install(ctx, agent)
}

// UninstallService unloads and removes the cc-notes serve LaunchAgent via launchctl.
func UninstallService(ctx context.Context) error {
	return launchd.Remove(ctx, launchctlRunner, ServiceLabel)
}

func (r serviceReconciler) install(ctx context.Context, agent launchd.Agent) error {
	wantPlist, err := agent.Plist()
	if err != nil {
		return err
	}
	if err := validateServiceProgram(agent.Program); err != nil {
		return err
	}
	plistPath, err := agent.PlistPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(agent.LogPath), 0o700); err != nil { //nolint:gosec
		return fmt.Errorf("toolserver: ensure log directory: %w", err)
	}

	domain := serviceDomain()
	target := domain + "/" + agent.Label

	exact, err := plistExact(plistPath, wantPlist)
	if err != nil {
		return err
	}
	if exact {
		out, code, err := r.run(ctx, launchctlPath, "print", target)
		if err != nil {
			return fmt.Errorf("toolserver: inspect agent %q: %w", agent.Label, err)
		}
		if code == 0 {
			if err := r.kickstart(ctx, target); err != nil {
				return fmt.Errorf("toolserver: kickstart agent %q: %w", agent.Label, err)
			}
			return nil
		}
		if !isLaunchctlNotLoaded(code) {
			return fmt.Errorf("toolserver: inspect agent %q: %w", agent.Label, launchctlError("print", out, code))
		}
		if err := r.bootstrap(ctx, domain, target, plistPath); err != nil {
			return fmt.Errorf("toolserver: bootstrap agent %q: %w", agent.Label, err)
		}
		if err := r.kickstart(ctx, target); err != nil {
			return fmt.Errorf("toolserver: kickstart agent %q: %w", agent.Label, err)
		}
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(plistPath), 0o700); err != nil { //nolint:gosec
		return fmt.Errorf("toolserver: ensure LaunchAgents directory: %w", err)
	}
	if err := durable.WriteFile(plistPath, wantPlist, 0o600); err != nil {
		return fmt.Errorf("toolserver: write agent plist: %w", err)
	}

	if err := r.bootoutAndWait(ctx, target); err != nil {
		return fmt.Errorf("toolserver: unload agent %q: %w", agent.Label, err)
	}
	if err := r.bootstrap(ctx, domain, target, plistPath); err != nil {
		return fmt.Errorf("toolserver: bootstrap agent %q: %w", agent.Label, err)
	}
	if err := r.kickstart(ctx, target); err != nil {
		return fmt.Errorf("toolserver: kickstart agent %q: %w", agent.Label, err)
	}
	return nil
}

func (r serviceReconciler) bootoutAndWait(ctx context.Context, target string) error {
	out, code, err := r.run(ctx, launchctlPath, "bootout", target)
	if err != nil {
		return fmt.Errorf("launchctl bootout: %w", err)
	}
	if isLaunchctlNotLoaded(code) {
		return nil
	}
	if code != 0 && !isLaunchctlInFlux(code) {
		return launchctlError("bootout", out, code)
	}
	return r.waitForUnload(ctx, target)
}

func (r serviceReconciler) waitForUnload(ctx context.Context, target string) error {
	deadline := r.now().Add(bootoutWaitTimeout)
	for {
		out, code, err := r.run(ctx, launchctlPath, "print", target)
		if err != nil {
			return fmt.Errorf("launchctl print: %w", err)
		}
		if isLaunchctlNotLoaded(code) {
			return nil
		}
		if code != 0 && !isLaunchctlInFlux(code) {
			return launchctlError("print", out, code)
		}
		if !r.now().Before(deadline) {
			return fmt.Errorf("launchctl bootout: %q still loaded after %s", target, bootoutWaitTimeout)
		}
		if err := r.wait(ctx, bootoutPollInterval); err != nil {
			return err
		}
	}
}

func (r serviceReconciler) bootstrap(ctx context.Context, domain, target, plistPath string) error {
	out, code, err := r.run(ctx, launchctlPath, "enable", target)
	if err != nil {
		return fmt.Errorf("launchctl enable: %w", err)
	}
	if code != 0 {
		return launchctlError("enable", out, code)
	}

	delay := bootstrapRetryDelay
	for attempt := 1; attempt <= bootstrapMaxAttempts; attempt++ {
		out, code, err := r.run(ctx, launchctlPath, "bootstrap", domain, plistPath)
		if err != nil {
			return fmt.Errorf("launchctl bootstrap: %w", err)
		}
		if code == 0 {
			return nil
		}
		if !isRetryableBootstrap(code) || attempt == bootstrapMaxAttempts {
			return launchctlError("bootstrap", out, code)
		}
		if err := r.wait(ctx, delay); err != nil {
			return err
		}
		delay *= 2
	}
	return nil
}

func (r serviceReconciler) kickstart(ctx context.Context, target string) error {
	delay := kickstartRetryDelay
	for attempt := 1; attempt <= kickstartMaxAttempts; attempt++ {
		out, code, err := r.run(ctx, launchctlPath, "kickstart", target)
		if err != nil {
			return fmt.Errorf("launchctl kickstart: %w", err)
		}
		if code == 0 {
			return nil
		}
		if !isLaunchctlInFlux(code) || attempt == kickstartMaxAttempts {
			return launchctlError("kickstart", out, code)
		}
		if err := r.wait(ctx, delay); err != nil {
			return err
		}
		delay *= 2
	}
	return nil
}

func validateServiceProgram(program string) error {
	info, err := os.Stat(program) //nolint:gosec
	if err != nil {
		return fmt.Errorf("toolserver: inspect program %q: %w", program, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("toolserver: program %q is not a regular file", program)
	}
	if info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("toolserver: program %q is not executable", program)
	}
	return nil
}

func plistExact(path string, want []byte) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("toolserver: inspect agent plist: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		return false, nil
	}
	got, err := os.ReadFile(path) //nolint:gosec
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("toolserver: read agent plist: %w", err)
	}
	return bytes.Equal(got, want), nil
}

func serviceDomain() string {
	return "gui/" + strconv.Itoa(os.Getuid())
}

func isLaunchctlNotLoaded(code int) bool {
	return code == launchctlExitNoProc || code == launchctlExitNotFound
}

func isLaunchctlInFlux(code int) bool {
	return code == launchctlExitInProg || code == launchctlExitAlready
}

func isRetryableBootstrap(code int) bool {
	return code == launchctlExitIO || isLaunchctlInFlux(code)
}

func launchctlError(verb, out string, code int) error {
	trimmed := strings.TrimSpace(out)
	if trimmed == "" {
		return fmt.Errorf("launchctl %s: exit status %d", verb, code)
	}
	return fmt.Errorf("launchctl %s: %s (exit status %d)", verb, trimmed, code)
}

func waitRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func launchctlRunner(ctx context.Context, path string, args ...string) (string, int, error) {
	out, err := exec.CommandContext(ctx, path, args...).CombinedOutput() //nolint:gosec // G204: daemonkit/launchd invokes launchctl with fixed arguments.
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() >= 0 {
		return string(out), exit.ExitCode(), nil
	}
	if err != nil {
		return string(out), -1, err
	}
	return string(out), 0, nil
}
