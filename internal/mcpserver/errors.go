package mcpserver

// Error codes returned in tool errors.
const (
	CodeNotFound           = "NOT_FOUND"
	CodePermissionDenied   = "PERMISSION_DENIED"
	CodeInvalidPath        = "INVALID_PATH"
	CodeInvalidInput       = "INVALID_INPUT"
	CodeInvalidSearchQuery = "INVALID_SEARCH_QUERY"
	CodeInitialSyncPending = "INITIAL_SYNC_PENDING"
	CodeContentTooLarge    = "CONTENT_TOO_LARGE"
	CodeInternal           = "INTERNAL_ERROR"
	CodeAlreadyExists      = "ALREADY_EXISTS"
	CodeRevisionConflict   = "REVISION_CONFLICT"
	CodeOutcomeUncertain   = "OUTCOME_UNCERTAIN"
	CodeStorageUnavailable = "STORAGE_UNAVAILABLE"
	CodeWriteFailed        = "WRITE_FAILED"
)

// ToolError is a tool failure. Its text is "<CODE>: <message>". Messages
// never contain the requested path, local paths, credentials or note content,
// with one exception: OUTCOME_UNCERTAIN names the path that was written, so
// the client can check it later.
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

	errWriteDenied   = toolErr(CodePermissionDenied, "writing to this path is not allowed")
	errNotCreatable  = toolErr(CodeInvalidPath, "notes cannot be created at this path")
	errContentLarge  = toolErr(CodeContentTooLarge, "content exceeds the maximum note size")
	errExists        = toolErr(CodeAlreadyExists, "a note already exists at this path")
	errUnavailable   = toolErr(CodeStorageUnavailable, "storage is not available for writing; nothing was written")
	errWriteRejected = toolErr(CodeWriteFailed, "the storage rejected the write; nothing was written")
)
