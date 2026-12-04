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
)

// ToolError is a tool failure. Its text is "<CODE>: <message>". Messages
// never contain the requested path, local paths, credentials or note content.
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
)
