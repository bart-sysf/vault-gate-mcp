package toolnames

import "testing"

func TestKnown(t *testing.T) {
	if len(Known) != 17 {
		t.Fatalf("len(Known) = %d, want 17", len(Known))
	}
	if !IsKnown("propose_note_update") || !IsKnown("list_notes") || IsKnown("delete_note") {
		t.Error("IsKnown")
	}
}
