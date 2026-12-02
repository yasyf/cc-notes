package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ccNotesCursorMCPJSON is the Cursor mcpServers entry pointing Cursor at the
// cc-notes stdio MCP server scoped to the active workspace folder.
var ccNotesCursorMCPJSON = json.RawMessage(`{"command":"cc-notes","args":["mcp","--dir","${workspaceFolder}"]}`)

// repoCursorMCPPath is the project-scoped Cursor MCP config under root.
func repoCursorMCPPath(root string) string {
	return filepath.Join(root, ".cursor", "mcp.json")
}

// registerCursorPlugin wires the cc-notes stdio MCP server into the Cursor
// mcp.json at path by shallow-merging an entry under mcpServers, preserving
// every other key and the existing key order.
func registerCursorPlugin(path string) error {
	top := orderedObject{vals: map[string]json.RawMessage{}}
	//nolint:gosec // G304: path is .cursor/mcp.json under the repo root this command manages.
	switch data, err := os.ReadFile(path); {
	case err == nil:
		if err := json.Unmarshal(data, &top); err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
	case !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("read %s: %w", path, err)
	}

	servers, err := top.sub("mcpServers")
	if err != nil {
		return err
	}
	servers.set("cc-notes", ccNotesCursorMCPJSON)
	raw, err := json.Marshal(servers)
	if err != nil {
		return fmt.Errorf("marshal mcpServers: %w", err)
	}
	top.set("mcpServers", raw)
	return writeSettings(path, top)
}
