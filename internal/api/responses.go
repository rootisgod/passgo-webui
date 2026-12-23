package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

type errorResponse struct {
	Error string `json:"error"`
}

type messageResponse struct {
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, errorResponse{Error: msg})
}

func writeMessage(w http.ResponseWriter, msg string) {
	writeJSON(w, http.StatusOK, messageResponse{Message: msg})
}

func writeBodyError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
}

// decodeJSONBody requires exactly one JSON value and consumes trailing
// whitespace so the request limit also applies after the first value.
func decodeJSONBody[T any](r *http.Request, v *T) error {
	if r.Body == nil {
		return io.EOF
	}
	dec := json.NewDecoder(r.Body)
	// Decoding null directly into a struct silently accepts the zero value.
	// Decode through the pointer to distinguish null from an empty object.
	if err := dec.Decode(&v); err != nil {
		return err
	}
	if v == nil {
		return errors.New("expected a JSON object")
	}
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		if err != nil {
			return err
		}
		return errors.New("expected a single JSON value")
	}
	return nil
}

func readJSON[T any](w http.ResponseWriter, r *http.Request, v *T) bool {
	if err := decodeJSONBody(r, v); err != nil {
		writeBodyError(w, err)
		return false
	}
	return true
}

// An absent body and an empty chunked body both mean "use defaults".
// ContentLength can be -1 even when the client sent a valid JSON object.
func readOptionalJSON[T any](w http.ResponseWriter, r *http.Request, v *T) bool {
	if err := decodeJSONBody(r, v); err != nil && !errors.Is(err, io.EOF) {
		writeBodyError(w, err)
		return false
	}
	return true
}
