package mcpserver

// Tool inputs and outputs. The JSON names are the wire contract.

// ListNotesIn is the input of list_notes.
type ListNotesIn struct {
	Folder    string `json:"folder,omitempty" jsonschema:"vault folder to list, empty for the whole vault"`
	Recursive *bool  `json:"recursive,omitempty" jsonschema:"include subfolders (default true)"`
	Cursor    string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call"`
	Limit     int    `json:"limit,omitempty" jsonschema:"maximum notes to return, 1-1000 (default 100)"`
}

// NoteSummary is one note in a listing.
type NoteSummary struct {
	Path         string `json:"path"`
	Title        string `json:"title"`
	Revision     string `json:"revision"`
	SizeBytes    int64  `json:"size_bytes"`
	LastModified string `json:"last_modified,omitempty"`
}

// ListNotesOut is the output of list_notes.
type ListNotesOut struct {
	Notes      []NoteSummary `json:"notes"`
	NextCursor string        `json:"next_cursor,omitempty"`
	Stale      bool          `json:"stale"`
}

// ListFoldersIn is the input of list_folders.
type ListFoldersIn struct {
	Parent    string `json:"parent,omitempty" jsonschema:"folder whose subfolders to list, empty for the vault root"`
	Recursive bool   `json:"recursive,omitempty" jsonschema:"include all descendants, not only direct children (default false)"`
}

// Folder is one folder in a listing.
type Folder struct {
	Path      string `json:"path"`
	NoteCount int    `json:"note_count"`
}

// ListFoldersOut is the output of list_folders.
type ListFoldersOut struct {
	Folders   []Folder `json:"folders"`
	Truncated bool     `json:"truncated"`
}

// ReadNoteIn is the input of read_note.
type ReadNoteIn struct {
	Path string `json:"path" jsonschema:"vault-relative note path, for example Projects/Plan.md"`
}

// Note is a note with its content.
type Note struct {
	Path         string `json:"path"`
	Title        string `json:"title"`
	Content      string `json:"content"`
	Revision     string `json:"revision"`
	SizeBytes    int64  `json:"size_bytes"`
	LastModified string `json:"last_modified,omitempty"`
}

// ReadNoteOut is the output of read_note.
type ReadNoteOut struct {
	Note
	Stale bool `json:"stale"`
}

// ReadNotesIn is the input of read_notes.
type ReadNotesIn struct {
	Paths []string `json:"paths" jsonschema:"1 to 20 distinct vault-relative note paths"`
}

// ItemError is the error of one read_notes item.
type ItemError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ReadNotesItem is the result for one requested path: a note or an error.
type ReadNotesItem struct {
	Path  string     `json:"path"`
	Note  *Note      `json:"note,omitempty"`
	Error *ItemError `json:"error,omitempty"`
}

// ReadNotesOut is the output of read_notes.
type ReadNotesOut struct {
	Notes []ReadNotesItem `json:"notes"`
	Stale bool            `json:"stale"`
}

// SearchIn is the input of search_notes.
type SearchIn struct {
	Query  string   `json:"query,omitempty" jsonschema:"words (all required), \"quoted phrases\" and prefix* terms; may be empty when tags are given"`
	Folder string   `json:"folder,omitempty" jsonschema:"only search below this folder"`
	In     string   `json:"in,omitempty" jsonschema:"all or title"`
	Limit  int      `json:"limit,omitempty" jsonschema:"maximum results, 1-50 (default 10)"`
	Tags   []string `json:"tags,omitempty" jsonschema:"only notes with all these tags (nested tags included), at most 10; query may be empty when tags are given"`
}

// SearchResult is one search hit.
type SearchResult struct {
	Path     string `json:"path"`
	Title    string `json:"title"`
	Snippet  string `json:"snippet"`
	Revision string `json:"revision"`
}

// SearchOut is the output of search_notes.
type SearchOut struct {
	Results []SearchResult `json:"results"`
	Stale   bool           `json:"stale"`
}

// StatusIn is the input of get_vault_status.
type StatusIn struct{}

// StatusOut is the output of get_vault_status.
type StatusOut struct {
	InitialSyncComplete bool   `json:"initial_sync_complete"`
	LastSuccessAt       string `json:"last_success_at,omitempty"`
	StorageReachable    bool   `json:"storage_reachable"`
	Stale               bool   `json:"stale"`
	AccessibleNotes     int    `json:"accessible_notes"`
}

// CreateNoteIn is the input of create_note.
type CreateNoteIn struct {
	Path    string `json:"path,omitempty" jsonschema:"exact vault-relative path of a note that must not exist yet, for example Projects/Garage.md; omit to generate a name from folder and title"`
	Folder  string `json:"folder,omitempty" jsonschema:"folder for a generated name, empty for the vault root"`
	Title   string `json:"title,omitempty" jsonschema:"title for a generated name; the server appends a unique suffix"`
	Content string `json:"content" jsonschema:"Markdown content of the new note"`
}

// ProposeNoteUpdateIn is the input of propose_note_update.
type ProposeNoteUpdateIn struct {
	TargetPath     string `json:"target_path" jsonschema:"note the proposal is about"`
	TargetRevision string `json:"target_revision" jsonschema:"revision of the target you based the proposal on"`
	Changes        string `json:"changes" jsonschema:"proposed changes, free-form Markdown"`
	Reason         string `json:"reason" jsonschema:"why the change is proposed, at most 1000 bytes"`
	Folder         string `json:"folder" jsonschema:"writable folder for the proposal note, empty for the vault root"`
}

// WriteOut is the output of the write tools.
type WriteOut struct {
	Path         string `json:"path"`
	Title        string `json:"title"`
	Revision     string `json:"revision"`
	SizeBytes    int64  `json:"size_bytes"`
	AtomicCreate bool   `json:"atomic_create"`
	OperationID  string `json:"operation_id"`
}

// AppendNoteIn is the input of append_note.
type AppendNoteIn struct {
	Path             string `json:"path" jsonschema:"vault-relative path of an existing note"`
	ExpectedRevision string `json:"expected_revision" jsonschema:"revision from your last read_note of this note"`
	Content          string `json:"content" jsonschema:"Markdown to append; a newline is inserted first when the note doesn't end with one"`
}

// EditNoteIn is the input of edit_note.
type EditNoteIn struct {
	Path             string `json:"path" jsonschema:"vault-relative path of an existing note"`
	ExpectedRevision string `json:"expected_revision" jsonschema:"revision from your last read_note of this note"`
	OldText          string `json:"old_text" jsonschema:"exact text to replace; must occur exactly once"`
	NewText          string `json:"new_text" jsonschema:"replacement text"`
}

// ReplaceNoteIn is the input of replace_note.
type ReplaceNoteIn struct {
	Path             string `json:"path" jsonschema:"vault-relative path of an existing note"`
	ExpectedRevision string `json:"expected_revision" jsonschema:"revision from your last read_note of this note"`
	Content          string `json:"content" jsonschema:"complete new Markdown content"`
}

// UpdateOut is the output of the update tools.
type UpdateOut struct {
	Path             string `json:"path"`
	Title            string `json:"title"`
	Revision         string `json:"revision"`
	PreviousRevision string `json:"previous_revision"`
	SizeBytes        int64  `json:"size_bytes"`
	AtomicUpdate     bool   `json:"atomic_update"`
	OperationID      string `json:"operation_id"`
	Changed          bool   `json:"changed"`
}

// NotePathIn is the input of the note metadata tools.
type NotePathIn struct {
	Path string `json:"path" jsonschema:"vault-relative note path, for example Projects/Plan.md"`
}

// NoteMetadataOut is the output of get_note_metadata.
type NoteMetadataOut struct {
	Path             string         `json:"path"`
	Title            string         `json:"title"`
	Revision         string         `json:"revision"`
	Frontmatter      map[string]any `json:"frontmatter"`
	FrontmatterError string         `json:"frontmatter_error,omitempty"`
	Aliases          []string       `json:"aliases"`
	Tags             []string       `json:"tags"`
	Stale            bool           `json:"stale"`
}

// OutlineHeading is one heading of a note.
type OutlineHeading struct {
	Level int    `json:"level"`
	Text  string `json:"text"`
	Line  int    `json:"line"`
}

// NoteOutlineOut is the output of get_note_outline.
type NoteOutlineOut struct {
	Headings  []OutlineHeading `json:"headings"`
	Truncated bool             `json:"truncated"`
	Stale     bool             `json:"stale"`
}

// OutgoingLink is one link of a note with its resolution.
type OutgoingLink struct {
	Raw        string   `json:"raw"`
	Kind       string   `json:"kind"`
	Embed      bool     `json:"embed"`
	Target     string   `json:"target"`
	Subpath    string   `json:"subpath"`
	Display    string   `json:"display"`
	Line       int      `json:"line"`
	Status     string   `json:"status"`
	Path       string   `json:"path,omitempty"`
	Candidates []string `json:"candidates,omitempty"`
}

// OutgoingLinksOut is the output of get_outgoing_links.
type OutgoingLinksOut struct {
	Links     []OutgoingLink `json:"links"`
	Truncated bool           `json:"truncated"`
	Stale     bool           `json:"stale"`
}

// Backlink is a link in another note that points to the requested note.
type Backlink struct {
	SourcePath  string `json:"source_path"`
	SourceTitle string `json:"source_title"`
	Line        int    `json:"line"`
	Raw         string `json:"raw"`
	Kind        string `json:"kind"`
	Embed       bool   `json:"embed"`
	Ambiguous   bool   `json:"ambiguous"`
}

// BacklinksOut is the output of get_backlinks.
type BacklinksOut struct {
	Backlinks []Backlink `json:"backlinks"`
	Truncated bool       `json:"truncated"`
	Stale     bool       `json:"stale"`
}

// ListTagsIn is the input of list_tags.
type ListTagsIn struct {
	Prefix string `json:"prefix,omitempty" jsonschema:"only this tag and its nested tags, for example project"`
}

// TagCount is one tag with the number of notes that have it.
type TagCount struct {
	Tag       string `json:"tag"`
	NoteCount int    `json:"note_count"`
}

// ListTagsOut is the output of list_tags.
type ListTagsOut struct {
	Tags      []TagCount `json:"tags"`
	Truncated bool       `json:"truncated"`
	Stale     bool       `json:"stale"`
}

// ListTasksIn is the input of list_tasks.
type ListTasksIn struct {
	Status string `json:"status,omitempty" jsonschema:"open (default), done or all"`
	Path   string `json:"path,omitempty" jsonschema:"only tasks in this note"`
	Folder string `json:"folder,omitempty" jsonschema:"only tasks in notes below this folder"`
	Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call"`
	Limit  int    `json:"limit,omitempty" jsonschema:"maximum tasks, 1-500 (default 100)"`
}

// TaskItem is one task checkbox.
type TaskItem struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Status  string `json:"status"`
	Done    bool   `json:"done"`
	Text    string `json:"text"`
	Heading string `json:"heading"`
}

// ListTasksOut is the output of list_tasks.
type ListTasksOut struct {
	Tasks      []TaskItem `json:"tasks"`
	NextCursor string     `json:"next_cursor,omitempty"`
	Stale      bool       `json:"stale"`
}
