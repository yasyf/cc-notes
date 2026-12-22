//go:build darwin

package toolserver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yasyf/daemonkit/launchd"
)

func writeExecutable(t *testing.T, path, body string) {
	t.Helper()
	//nolint:gosec // G306: the fixture stands in for an installed executable.
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func makeFakeHomebrewProgram(t *testing.T, root, ver string) (linkPath, cellarPath string) {
	t.Helper()
	cellarPath = filepath.Join(root, "Cellar", "cc-notes", ver, "bin", "cc-notes")
	if err := os.MkdirAll(filepath.Dir(cellarPath), 0o700); err != nil {
		t.Fatalf("MkdirAll cellar: %v", err)
	}
	writeExecutable(t, cellarPath, "#!/bin/sh\nexit 0\n")

	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatalf("MkdirAll bin: %v", err)
	}
	linkPath = filepath.Join(binDir, "cc-notes")
	if err := os.Symlink(filepath.Join("..", "Cellar", "cc-notes", ver, "bin", "cc-notes"), linkPath); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	return linkPath, cellarPath
}

func setupTestLaunchAgents(t *testing.T) (home, launchAgentsDir string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("DAEMONKIT_HOME", home)
	launchAgentsDir = filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(launchAgentsDir, 0o700); err != nil {
		t.Fatalf("MkdirAll LaunchAgents: %v", err)
	}
	return home, launchAgentsDir
}

func TestServiceAgentPlistGeneration(t *testing.T) {
	program := "/opt/homebrew/bin/cc-notes"
	socketPath := DefaultSocketPath("/Users/example")
	logPath := "/Users/example/.daemonkit/a/cc-notes-serve/daemon.log"

	wantSocket := "/Users/example/.local/state/agent-core/tools/cc-notes.sock"
	if socketPath != wantSocket {
		t.Fatalf("DefaultSocketPath = %q, want %q", socketPath, wantSocket)
	}

	agent, err := ServiceAgent(program, socketPath, logPath)
	if err != nil {
		t.Fatalf("ServiceAgent: %v", err)
	}
	if agent.Label != ServiceLabel {
		t.Fatalf("Label = %q, want %q", agent.Label, ServiceLabel)
	}
	if agent.RestartPolicy != launchd.RestartAlways {
		t.Fatalf("RestartPolicy = %v, want RestartAlways", agent.RestartPolicy)
	}

	raw, err := agent.Plist()
	if err != nil {
		t.Fatalf("agent.Plist: %v", err)
	}
	plist := string(raw)

	for _, want := range []string{
		"<key>Label</key>\n    <string>com.yasyf.cc-notes.serve</string>",
		"<string>" + program + "</string>",
		"<string>serve</string>",
		"<string>--socket</string>",
		"<string>" + wantSocket + "</string>",
		"<key>RunAtLoad</key>\n    <true/>",
		"<key>KeepAlive</key>\n    <true/>",
		"<key>ExitTimeOut</key>\n    <integer>30</integer>",
		"<key>StandardOutPath</key>\n    <string>" + logPath + "</string>",
		"<key>StandardErrorPath</key>\n    <string>" + logPath + "</string>",
		"<key>" + launchd.OwnerEnvKey + "</key>\n        <string>daemonkit</string>",
		"<key>PATH</key>\n        <string>/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("generated plist missing %q:\n%s", want, plist)
		}
	}

	if _, err := ServiceAgent("relative/cc-notes", socketPath, logPath); err == nil {
		t.Fatal("ServiceAgent accepted relative program path")
	}
	if _, err := ServiceAgent(program, "relative/cc-notes.sock", logPath); err == nil {
		t.Fatal("ServiceAgent accepted relative socket path")
	}
	if _, err := ServiceAgent(program, "/Users/example/../cc-notes.sock", logPath); err == nil {
		t.Fatal("ServiceAgent accepted unclean socket path")
	}
	if _, err := ServiceAgent(program, socketPath, "relative/daemon.log"); err == nil {
		t.Fatal("ServiceAgent accepted relative log path")
	}
}

func TestInstallServiceAcceptsSymlinkAndWaitsForBootoutBeforeBootstrap(t *testing.T) {
	home, launchAgentsDir := setupTestLaunchAgents(t)
	root := t.TempDir()
	linkPath, oldCellar := makeFakeHomebrewProgram(t, root, "2.0.0")

	socketPath := DefaultSocketPath(home)
	logPath := filepath.Join(home, "logs", "daemon.log")

	oldAgent, err := ServiceAgent(oldCellar, socketPath, logPath)
	if err != nil {
		t.Fatalf("old ServiceAgent: %v", err)
	}
	oldPlist, err := oldAgent.Plist()
	if err != nil {
		t.Fatalf("old Plist: %v", err)
	}
	plistPath := filepath.Join(launchAgentsDir, ServiceLabel+".plist")
	if err := os.WriteFile(plistPath, oldPlist, 0o600); err != nil {
		t.Fatalf("seed old plist: %v", err)
	}

	agent, err := ServiceAgent(linkPath, socketPath, logPath)
	if err != nil {
		t.Fatalf("ServiceAgent: %v", err)
	}

	domain := serviceDomain()
	target := domain + "/" + ServiceLabel
	var argv [][]string
	printCalls := 0
	bootstrapCalls := 0
	clock := time.Unix(1_700_000_000, 0)

	r := serviceReconciler{
		run: func(_ context.Context, _ string, args ...string) (string, int, error) {
			argv = append(argv, append([]string(nil), args...))
			switch args[0] {
			case "bootout":
				return "", 0, nil
			case "print":
				printCalls++
				if printCalls < 3 {
					return "state = terminating", 0, nil
				}
				return "Could not find service", launchctlExitNotFound, nil
			case "enable":
				return "", 0, nil
			case "bootstrap":
				bootstrapCalls++
				if bootstrapCalls == 1 {
					return "Bootstrap failed: 5: Input/output error", launchctlExitIO, nil
				}
				return "", 0, nil
			case "kickstart":
				return "", 0, nil
			default:
				t.Fatalf("unexpected launchctl verb: %v", args)
				return "", 1, nil
			}
		},
		wait: func(_ context.Context, d time.Duration) error {
			clock = clock.Add(d)
			return nil
		},
		now: func() time.Time { return clock },
	}

	if err := r.install(context.Background(), agent); err != nil {
		t.Fatalf("install: %v", err)
	}

	want := [][]string{
		{"bootout", target},
		{"print", target},
		{"print", target},
		{"print", target},
		{"enable", target},
		{"bootstrap", domain, plistPath},
		{"bootstrap", domain, plistPath},
		{"kickstart", target},
	}
	if !slices.EqualFunc(argv, want, slices.Equal[[]string]) {
		t.Fatalf("launchctl argv =\n%q\nwant:\n%q", argv, want)
	}

	gotBytes, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatalf("read installed plist: %v", err)
	}
	info, err := os.Lstat(plistPath)
	if err != nil {
		t.Fatalf("lstat installed plist: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("plist perm = %#o, want 0600", info.Mode().Perm())
	}
	got := string(gotBytes)
	if !strings.Contains(got, "<string>"+linkPath+"</string>") {
		t.Fatalf("installed plist missing symlink path %q:\n%s", linkPath, got)
	}
	if strings.Contains(got, "Cellar") {
		t.Fatalf("installed plist pinned Cellar path:\n%s", got)
	}
	if !strings.Contains(got, "<key>"+launchd.OwnerEnvKey+"</key>") {
		t.Fatalf("installed plist missing ownership marker:\n%s", got)
	}
}

func TestInstallServiceReconcileCases(t *testing.T) {
	domain := serviceDomain()
	target := domain + "/" + ServiceLabel

	tests := []struct {
		name      string
		seedExact bool
		run       func(args ...string) (string, int, error)
		wantVerbs []string
		wantErr   string
	}{
		{
			name: "fresh install skips print poll when bootout reports not loaded",
			run: func(args ...string) (string, int, error) {
				if args[0] == "bootout" {
					return "Boot-out failed: 3: No such process", launchctlExitNoProc, nil
				}
				return "", 0, nil
			},
			wantVerbs: []string{"bootout", "enable", "bootstrap", "kickstart"},
		},
		{
			name:      "byte-exact loaded agent only kickstarts",
			seedExact: true,
			run: func(...string) (string, int, error) {
				return "", 0, nil
			},
			wantVerbs: []string{"print", "kickstart"},
		},
		{
			name:      "byte-exact unloaded agent bootstraps without bootout",
			seedExact: true,
			run: func(args ...string) (string, int, error) {
				if args[0] == "print" {
					return "Could not find service", launchctlExitNotFound, nil
				}
				return "", 0, nil
			},
			wantVerbs: []string{"print", "enable", "bootstrap", "kickstart"},
		},
		{
			name: "bootstrap refusal is not retried",
			run: func(args ...string) (string, int, error) {
				switch args[0] {
				case "bootout":
					return "Boot-out failed: 3: No such process", launchctlExitNoProc, nil
				case "bootstrap":
					return "Bootstrap failed: 1: Operation not permitted", 1, nil
				default:
					return "", 0, nil
				}
			},
			wantVerbs: []string{"bootout", "enable", "bootstrap"},
			wantErr:   "Operation not permitted",
		},
		{
			name: "bootout timeout fails without bootstrapping",
			run: func(...string) (string, int, error) {
				return "", 0, nil
			},
			wantErr: "still loaded",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home, launchAgentsDir := setupTestLaunchAgents(t)
			root := t.TempDir()
			linkPath, _ := makeFakeHomebrewProgram(t, root, "2.0.0")
			agent, err := ServiceAgent(linkPath, DefaultSocketPath(home), filepath.Join(home, "logs", "daemon.log"))
			if err != nil {
				t.Fatalf("ServiceAgent: %v", err)
			}
			plistPath := filepath.Join(launchAgentsDir, ServiceLabel+".plist")
			if tt.seedExact {
				wantPlist, err := agent.Plist()
				if err != nil {
					t.Fatalf("agent.Plist: %v", err)
				}
				if err := os.WriteFile(plistPath, wantPlist, 0o600); err != nil {
					t.Fatalf("seed plist: %v", err)
				}
			}

			var verbs []string
			clock := time.Unix(1_700_000_000, 0)
			r := serviceReconciler{
				run: func(_ context.Context, _ string, args ...string) (string, int, error) {
					verbs = append(verbs, args[0])
					if args[0] == "bootout" || args[0] == "print" || args[0] == "enable" || args[0] == "kickstart" {
						if args[1] != target {
							t.Errorf("launchctl %s target = %q, want %q", args[0], args[1], target)
						}
					}
					if args[0] == "bootstrap" && (args[1] != domain || args[2] != plistPath) {
						t.Errorf("launchctl bootstrap args = %q, want [%q %q]", args[1:], domain, plistPath)
					}
					return tt.run(args...)
				},
				wait: func(_ context.Context, d time.Duration) error {
					clock = clock.Add(d)
					return nil
				},
				now: func() time.Time { return clock },
			}

			err = r.install(context.Background(), agent)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("install err = %v, want substring %q", err, tt.wantErr)
				}
				if tt.name == "bootout timeout fails without bootstrapping" && slices.Contains(verbs, "bootstrap") {
					t.Fatalf("bootstrap ran despite bootout timeout: %v", verbs)
				}
			} else if err != nil {
				t.Fatalf("install: %v", err)
			}
			if tt.wantVerbs != nil && !slices.Equal(verbs, tt.wantVerbs) {
				t.Fatalf("verbs = %v, want %v", verbs, tt.wantVerbs)
			}
		})
	}
}

func TestInstallServiceRejectsBrokenSymlinkProgram(t *testing.T) {
	home, launchAgentsDir := setupTestLaunchAgents(t)
	root := t.TempDir()
	brokenLink := filepath.Join(root, "cc-notes")
	if err := os.Symlink(filepath.Join(root, "missing", "cc-notes"), brokenLink); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	agent, err := ServiceAgent(brokenLink, DefaultSocketPath(home), filepath.Join(home, "logs", "daemon.log"))
	if err != nil {
		t.Fatalf("ServiceAgent: %v", err)
	}

	called := false
	r := serviceReconciler{
		run: func(_ context.Context, _ string, _ ...string) (string, int, error) {
			called = true
			return "", 0, nil
		},
		wait: func(context.Context, time.Duration) error { return nil },
		now:  time.Now,
	}

	if err := r.install(context.Background(), agent); err == nil {
		t.Fatal("install accepted broken symlink program")
	}
	if called {
		t.Fatal("launchctl ran for broken symlink program")
	}
	if _, err := os.Lstat(filepath.Join(launchAgentsDir, ServiceLabel+".plist")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("plist written for broken symlink program: err=%v", err)
	}
}
