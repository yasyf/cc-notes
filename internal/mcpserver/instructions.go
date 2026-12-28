package mcpserver

const instructions = `cc-notes stores durable records as git objects on refs/cc-notes/* — synced with the repo and shared across agents, branches, and sessions, unlike ephemeral session todos. Use the 18 exposed MCP tools for frequent operations and the ccn CLI (` + "`ccn --help`" + `) for the full surface.

IDs accept short prefixes. Prefer durable records over loose handoff files in the tree. Load the ` + "`using-cc-notes`" + ` skill (and ` + "`references/mcp-tools.md`" + `) for the MCP tool catalog, caller hints, and workflows.`
