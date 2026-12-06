package ui

import "github.com/a-h/templ"

// Viewer is the signed-in user as the layout shows them.
type Viewer struct {
	Name     string
	Username string
}

// Form carries submitted values and translated validation messages back
// into a re-rendered form.
type Form struct {
	Values map[string]string
	// Errors maps field names to translated messages.
	Errors map[string]string
	// Alert is a translated message about the form as a whole.
	Alert string
	// Notice is a translated message about something that worked.
	Notice string
}

// Value returns the submitted value of a field.
func (f Form) Value(name string) string { return f.Values[name] }

// Error returns the message for a field, or "".
func (f Form) Error(name string) string { return f.Errors[name] }

// Field describes a labelled text input.
type Field struct {
	ID           string
	Name         string
	Label        string
	Type         string
	Autocomplete string
	// Hint is optional helper text under the input.
	Hint string
	// LabelNote is optional muted text after the label, e.g. "(optional)".
	LabelNote string
	Required  bool
	// Attrs are extra input attributes (e.g. Datastar).
	Attrs templ.Attributes
}

// AccountView is the account page.
type AccountView struct {
	Form Form
	// OPDSURL is the catalog address for e-reader apps, or "".
	OPDSURL string
	Tokens  []TokenRow
	// NewToken is a token just made, shown this once, or "".
	NewToken string
	// Bookmarklet is the javascript: link that saves the page it runs on,
	// APIURL the REST endpoint for saving and MCPURL the MCP endpoint; all
	// "" without a base URL.
	Bookmarklet string
	APIURL      string
	MCPURL      string
}

// CaptureView is the page that saves a shared link, or the page the
// bookmarklet sends.
type CaptureView struct {
	Form Form
}

// TokenRow is one API token.
type TokenRow struct {
	ID   string
	Name string
	// Used says when it was last used, already translated.
	Used string
}
