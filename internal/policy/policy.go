// Package policy decides what one MCP client may read and which tools it may
// call, and where it may create notes. Every check is made note by note; there is no folder-level shortcut.
package policy

import (
	"github.com/bart-sysf/vault-gate-mcp/internal/config"
	"github.com/bart-sysf/vault-gate-mcp/internal/vaultpath"
)

// Policy is the read and write permission and tool allowlist of one client.
type Policy struct {
	client    string
	read      []string
	write     []string
	deny      []string
	writeMode string
	tools     map[string]bool // nil grants every tool
}

// New builds the policy of client c.
func New(c config.Client) *Policy {
	p := &Policy{
		client:    c.Name,
		read:      append([]string(nil), c.Permissions.Read...),
		write:     append([]string(nil), c.Permissions.Write...),
		deny:      append([]string(nil), c.Permissions.Deny...),
		writeMode: c.Permissions.WriteMode,
	}
	if len(c.Permissions.Tools) > 0 {
		p.tools = make(map[string]bool, len(c.Permissions.Tools))
		for _, t := range c.Permissions.Tools {
			p.tools[t] = true
		}
	}
	return p
}

// Client returns the client name.
func (p *Policy) Client() string { return p.client }

// CanRead reports whether the client may read the vault path: it matches at
// least one read pattern and no deny pattern. An empty read list allows
// nothing.
func (p *Policy) CanRead(path string) bool {
	return vaultpath.MatchAny(p.read, path) && !vaultpath.MatchAny(p.deny, path)
}

// Grants reports whether the client may use tool. An empty tools list grants
// every tool.
func (p *Policy) Grants(tool string) bool {
	return p.tools == nil || p.tools[tool]
}

// CanWrite reports whether the client may write the vault path: it matches
// at least one write pattern and no deny pattern.
func (p *Policy) CanWrite(path string) bool {
	return vaultpath.MatchAny(p.write, path) && !vaultpath.MatchAny(p.deny, path)
}

// CanCreate reports whether the client gets the write tools: its write mode
// is not read_only and it has write patterns.
func (p *Policy) CanCreate() bool {
	return p.writeMode != "" && p.writeMode != "read_only" && len(p.write) > 0
}

// CanUpdate reports whether the client gets the update tools: its write mode
// is guarded or conditional and it has write patterns.
func (p *Policy) CanUpdate() bool {
	return (p.writeMode == "guarded" || p.writeMode == "conditional") && len(p.write) > 0
}

// WriteMode returns the client's write mode.
func (p *Policy) WriteMode() string { return p.writeMode }
