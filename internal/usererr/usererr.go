// Package usererr holds the errors that entraws shows to the user as they are.
package usererr

import "fmt"

// Error has a text that is safe and useful to print.
type Error struct {
	text string
	err  error
}

func New(format string, args ...any) *Error {
	return Wrap(nil, format, args...)
}

// Wrap lets callers match err with errors.Is. Its text is not shown.
func Wrap(err error, format string, args ...any) *Error {
	return &Error{text: fmt.Sprintf(format, args...), err: err}
}

func (e *Error) Error() string { return e.text }

func (e *Error) Unwrap() error { return e.err }
