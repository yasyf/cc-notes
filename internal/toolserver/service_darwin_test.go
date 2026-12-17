//go:build darwin

package toolserver_test

import (
	"strings"
	"testing"

	"github.com/yasyf/cc-notes/internal/toolserver"
	"github.com/yasyf/daemonkit"
	"github.com/yasyf/daemonkit/launchd"
)

func TestServiceAgentPlistGeneration(t *testing.T) {
	program := "/opt/homebrew/Cellar/cc-notes/1.0.0/bin/cc-notes"
	socketPath := toolserver.DefaultSocketPath("/Users/example")
	logPath := "/Users/example/.cc-notes/serve.log"

	wantSocket := "/Users/example/.local/state/agent-core/tools/cc-notes.sock"
	if socketPath != wantSocket {
		t.Fatalf("DefaultSocketPath = %q, want %q", socketPath, wantSocket)
	}

	agent, err := toolserver.ServiceAgent(program, socketPath, logPath)
	if err != nil {
		t.Fatalf("ServiceAgent: %v", err)
	}
	if agent.Label != toolserver.ServiceLabel {
		t.Fatalf("Label = %q, want %q", agent.Label, toolserver.ServiceLabel)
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
		"<key>PATH</key>\n        <string>" + daemonkit.AgentPath + "</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("generated plist missing %q:\n%s", want, plist)
		}
	}

	if _, err := toolserver.ServiceAgent("relative/cc-notes", socketPath, logPath); err == nil {
		t.Fatal("ServiceAgent accepted relative program path")
	}
	if _, err := toolserver.ServiceAgent(program, "relative/cc-notes.sock", logPath); err == nil {
		t.Fatal("ServiceAgent accepted relative socket path")
	}
	if _, err := toolserver.ServiceAgent(program, socketPath, "relative/serve.log"); err == nil {
		t.Fatal("ServiceAgent accepted relative log path")
	}
}
