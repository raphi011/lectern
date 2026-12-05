// Package form holds the validation error type domain packages return and
// the web layer turns into messages next to form fields.
package form

import (
	"slices"
	"strings"

	"github.com/raphi011/lectern/internal/i18n"
)

// FieldErrors maps form field names to the message describing what is wrong
// with them. It is returned by methods that validate input.
type FieldErrors map[string]i18n.Key

func (e FieldErrors) Error() string {
	fields := make([]string, 0, len(e))
	for f := range e {
		fields = append(fields, f)
	}
	slices.Sort(fields)
	return "invalid " + strings.Join(fields, ", ")
}

// OrNil returns e, or nil when it is empty, so callers can return it as an
// error directly.
func (e FieldErrors) OrNil() error {
	if len(e) == 0 {
		return nil
	}
	return e
}
