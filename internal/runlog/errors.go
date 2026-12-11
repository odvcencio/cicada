package runlog

import "fmt"

// Error codes the "cicada log" command reports in its JSON error document.
const (
	CodeStoreUnreadable = "store_unreadable"
	CodeUnknownRun      = "unknown_run"
	CodeUnknownSession  = "unknown_session"
	CodeUnknownScore    = "unknown_score"
	CodeUsage           = "usage"
)

// Error is a failure of a reader view. Code is the stable name; Message is
// for people.
type Error struct {
	Code    string
	Message string
	Err     error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Err)
	}
	return e.Code + ": " + e.Message
}

func (e *Error) Unwrap() error { return e.Err }

// Is makes errors.Is(err, ErrUnknownRun) true for any Error with that code.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code == e.Code
}

// Exit is the process exit status the command uses for this error: 2 for a
// usage error, 1 for everything else.
func (e *Error) Exit() int {
	if e.Code == CodeUsage {
		return 2
	}
	return 1
}

// Sentinels for errors.Is.
var (
	ErrStoreUnreadable = &Error{Code: CodeStoreUnreadable}
	ErrUnknownRun      = &Error{Code: CodeUnknownRun}
	ErrUnknownSession  = &Error{Code: CodeUnknownSession}
	ErrUnknownScore    = &Error{Code: CodeUnknownScore}
	ErrUsage           = &Error{Code: CodeUsage}
)
