package mcpserver

// Error codes returned in tool errors.
const (
	CodeNotFound             = "NOT_FOUND"
	CodePermissionDenied     = "PERMISSION_DENIED"
	CodeInvalidPath          = "INVALID_PATH"
	CodeInvalidInput         = "INVALID_INPUT"
	CodeInvalidSearchQuery   = "INVALID_SEARCH_QUERY"
	CodeInitialSyncPending   = "INITIAL_SYNC_PENDING"
	CodeContentTooLarge      = "CONTENT_TOO_LARGE"
	CodeInternal             = "INTERNAL_ERROR"
	CodeAlreadyExists        = "ALREADY_EXISTS"
	CodeRevisionConflict     = "REVISION_CONFLICT"
	CodeOutcomeUncertain     = "OUTCOME_UNCERTAIN"
	CodeStorageUnavailable   = "STORAGE_UNAVAILABLE"
	CodeWriteFailed          = "WRITE_FAILED"
	CodeNoMatch              = "NO_MATCH"
	CodeAmbiguousMatch       = "AMBIGUOUS_MATCH"
	CodeUnsupportedWriteMode = "UNSUPPORTED_WRITE_MODE"
)

// ToolError is a tool failure. Its text is "<CODE>: <message>". Messages
// never contain the requested path, local paths, credentials or note content,
// with one exception: OUTCOME_UNCERTAIN names the path that was written, so
// the client can check it later. REVISION_CONFLICT names revisions, conflict
// ids and operation ids, never paths.
type ToolError struct {
	Code, Message string
}

func (e *ToolError) Error() string { return e.Code + ": " + e.Message }

func toolErr(code, msg string) *ToolError { return &ToolError{Code: code, Message: msg} }

var (
	errInvalidNotePath   = toolErr(CodeInvalidPath, "invalid note path")
	errInvalidFolderPath = toolErr(CodeInvalidPath, "invalid folder path")
	errPermissionDenied  = toolErr(CodePermissionDenied, "access to this path is not allowed")
	errNotFound          = toolErr(CodeNotFound, "note not found")
	errSyncPending       = toolErr(CodeInitialSyncPending, "the vault has not been synchronized yet")
	errTooLarge          = toolErr(CodeContentTooLarge, "response size limit reached")
	errInvalidCursor     = toolErr(CodeInvalidInput, "invalid cursor")
	errQueryUnparsable   = toolErr(CodeInvalidSearchQuery, "query could not be parsed")
	errInternal          = toolErr(CodeInternal, "internal error")

	errInvalidTag    = toolErr(CodeInvalidInput, "invalid tag")
	errTooManyTags   = toolErr(CodeInvalidInput, "tags must hold at most 10 entries")
	errTaskStatus    = toolErr(CodeInvalidInput, "status must be open, done or all")
	errPathAndFolder = toolErr(CodeInvalidInput, "give path or folder, not both")

	errWriteDenied   = toolErr(CodePermissionDenied, "writing to this path is not allowed")
	errNotCreatable  = toolErr(CodeInvalidPath, "notes cannot be created at this path")
	errContentLarge  = toolErr(CodeContentTooLarge, "content exceeds the maximum note size")
	errExists        = toolErr(CodeAlreadyExists, "a note already exists at this path")
	errUnavailable   = toolErr(CodeStorageUnavailable, "storage is not available for writing; nothing was written")
	errWriteRejected = toolErr(CodeWriteFailed, "the storage rejected the write; nothing was written")

	errNoMatch         = toolErr(CodeNoMatch, "old_text was not found in the note")
	errUnsupportedMode = toolErr(CodeUnsupportedWriteMode, "the conditional write mode needs storage with conditional overwrites; nothing was written")
	errBackupFull      = toolErr(CodeWriteFailed, "the space for backups is full; nothing was written")
	errBackupFailed    = toolErr(CodeInternal, "the backup could not be saved; nothing was written")
)
