// Package apperr defines the errors the domain packages return so the HTTP
// layer can map them to status codes without knowing any business rules.
//
//	*Validation -> 400 Bad Request
//	ErrNotFound -> 404 Not Found
//	*Conflict   -> 409 Conflict
//	anything else -> 500 Internal Server Error
package apperr

import (
	"errors"
	"strings"
)

// ErrNotFound means the requested record does not exist.
var ErrNotFound = errors.New("not found")

// FieldError is one problem with one input field.
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// Validation collects every problem found in a request, so the client can fix
// them all at once instead of one per round trip.
type Validation struct {
	Fields []FieldError
}

func (v *Validation) Error() string {
	parts := make([]string, len(v.Fields))
	for i, f := range v.Fields {
		parts[i] = f.Field + " " + f.Message
	}
	return "invalid request: " + strings.Join(parts, "; ")
}

// Add records a problem with a field.
func (v *Validation) Add(field, message string) {
	v.Fields = append(v.Fields, FieldError{Field: field, Message: message})
}

// Err returns v as an error if any problem was recorded, otherwise nil.
func (v *Validation) Err() error {
	if v == nil || len(v.Fields) == 0 {
		return nil
	}
	return v
}

// Invalid is a shortcut for a single-field validation error.
func Invalid(field, message string) error {
	return &Validation{Fields: []FieldError{{Field: field, Message: message}}}
}

// Conflict means the request was valid but cannot be applied to the current
// state, e.g. not enough stock. Details is returned to the client as-is.
type Conflict struct {
	Message string
	Details any
}

func (c *Conflict) Error() string { return c.Message }
