// Package toolnames lists every MCP tool name the server knows. It is a leaf
// package so that configuration validation can use it without importing the
// policy code.
package toolnames

import "slices"

// Known lists every tool name a client's permissions.tools may name,
// including tools that later milestones register.
var Known = []string{
	"list_notes", "list_folders", "read_note", "read_notes", "search_notes",
	"get_note_metadata", "get_note_outline", "get_backlinks", "get_outgoing_links",
	"list_tags", "list_tasks", "get_vault_status",
	"create_note", "append_note", "edit_note", "replace_note", "propose_note_update",
}

// IsKnown reports whether name is in Known.
func IsKnown(name string) bool { return slices.Contains(Known, name) }
