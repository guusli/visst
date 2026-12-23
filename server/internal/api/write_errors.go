package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
)

const (
	msgRequireNonGuest = "Guests cannot perform this action"
)

var errRecordNotFound = errors.New("record not found")

// validationError is ActiveRecord::RecordInvalid as the API renders it: a
// 422 with the message.
type validationError struct{ message string }

func (e validationError) Error() string { return e.message }

// recordInvalid is the error.record.errors.full_messages.to_sentence that
// Api::V1::BaseController renders for ActiveRecord::RecordInvalid.
func recordInvalid(messages []string) error {
	return validationError{message: toSentence(messages)}
}

// unprocessableError is a message Rails renders as it is with a 422.
type unprocessableError string

func (e unprocessableError) Error() string { return string(e) }

// writeFailed answers a failed write the way Api::V1::BaseController's
// rescue_from handlers do, or hands it to Rails; false when err is nil.
// Only a write that has not committed anything may fail with
// errLeaveToRails.
func (s *Server) writeFailed(w http.ResponseWriter, r *http.Request, err error) bool {
	var param paramError
	var invalid validationError
	var unprocessable unprocessableError
	switch {
	case err == nil:
		return false
	case errors.Is(err, errLeaveToRails):
		s.handWriteToRails(w, r)
	case errors.Is(err, errRecordNotFound):
		writeError(w, http.StatusNotFound, msgNotFound)
	case errors.As(err, &param):
		writeError(w, http.StatusUnprocessableEntity, param.Error())
	case errors.As(err, &invalid):
		writeError(w, http.StatusUnprocessableEntity, invalid.message)
	case errors.As(err, &unprocessable):
		writeError(w, http.StatusUnprocessableEntity, unprocessable.Error())
	default:
		internalError(w, r, err)
	}
	return true
}

func writeInvalidParam(w http.ResponseWriter, name string) {
	writeError(w, http.StatusUnprocessableEntity, invalidParam(name).Error())
}

// requireMember is BaseController#require_member.
func requireMember(w http.ResponseWriter, current *Current) bool {
	if current.User.Role == "guest" {
		writeError(w, http.StatusForbidden, msgRequireNonGuest)
		return false
	}
	return true
}

func notFoundAs(err error, what string) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return errRecordNotFound
	}
	return fmt.Errorf("%s: %w", what, err)
}

// toSentence is Array#to_sentence in English.
func toSentence(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	case 2:
		return items[0] + " and " + items[1]
	}
	return strings.Join(items[:len(items)-1], ", ") + ", and " + items[len(items)-1]
}
