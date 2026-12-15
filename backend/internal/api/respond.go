package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/easyvege/backend/internal/apperr"
)

const maxBodyBytes = 1 << 20 // 1 MiB is far more than any valid request needs

// errorBody is the shape of every error response:
//
//	{"error": "invalid request", "details": [{"field": "quantity", "message": "must be greater than 0"}]}
type errorBody struct {
	Error   string `json:"error"`
	Details any    `json:"details,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Warn("write response", "err", err)
	}
}

// writeError maps a domain error to an HTTP status (see package apperr).
// Unexpected errors are logged and hidden behind a generic 500 message.
func writeError(w http.ResponseWriter, r *http.Request, err error) {
	var validation *apperr.Validation
	var conflict *apperr.Conflict
	switch {
	case errors.As(err, &validation):
		writeJSON(w, http.StatusBadRequest, errorBody{Error: "invalid request", Details: validation.Fields})
	case errors.As(err, &conflict):
		writeJSON(w, http.StatusConflict, errorBody{Error: conflict.Message, Details: conflict.Details})
	case errors.Is(err, apperr.ErrNotFound):
		writeJSON(w, http.StatusNotFound, errorBody{Error: "not found"})
	case errors.Is(err, r.Context().Err()) && r.Context().Err() != nil:
		// Client went away; nobody is listening for a response.
	default:
		slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		writeJSON(w, http.StatusInternalServerError, errorBody{Error: "internal server error"})
	}
}

// decodeJSON reads a JSON request body into dst, rejecting unknown fields
// (catches typos such as "quantitiy") and trailing data. Problems become a
// 400 with a message that says what is wrong.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if ct := r.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(ct, "application/json") {
		return apperr.Invalid("body", "Content-Type must be application/json")
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return apperr.Invalid(jsonErrorField(err), jsonErrorMessage(err))
	}
	if dec.More() {
		return apperr.Invalid("body", "must contain a single JSON object")
	}
	return nil
}

func jsonErrorField(err error) string {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) && typeErr.Field != "" {
		return typeErr.Field
	}
	return "body"
}

func jsonErrorMessage(err error) string {
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	var maxErr *http.MaxBytesError
	switch {
	case errors.Is(err, io.EOF):
		return "is required (send a JSON object)"
	case errors.As(err, &syntaxErr), errors.Is(err, io.ErrUnexpectedEOF):
		return "is not valid JSON"
	case errors.As(err, &typeErr):
		return fmt.Sprintf("must be of type %s", typeErr.Type)
	case errors.As(err, &maxErr):
		return "is too large"
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		return "has an " + strings.TrimPrefix(err.Error(), "json: ")
	default:
		// e.g. a quantity that is not a number: the message comes from inventory.Qty.
		return strings.TrimPrefix(err.Error(), "json: ")
	}
}
