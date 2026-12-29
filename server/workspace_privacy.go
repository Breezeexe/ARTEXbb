package server

import (
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/internal/outputguard"
)

// Only log the registered route, not a path, query, body or storage error
// supplied by the request. The log sink timestamps the event.
func logPrivateRefusal(r *http.Request, companyID int64) {
	// Shared knowledge belongs to the operator, not to an arbitrary program.
	program := "global"
	if companyID > 0 {
		program = strconv.FormatInt(companyID, 10)
	}
	log.Printf("[audit] action=%q program=%s reason=sensitive_content", r.Pattern, program)
}

func rejectSensitiveContent(w http.ResponseWriter, r *http.Request, companyID int64, err error) bool {
	if !errors.Is(err, outputguard.ErrSensitive) {
		return false
	}
	logPrivateRefusal(r, companyID)
	writeErr(w, http.StatusBadRequest, "Remove credentials before saving or downloading this content")
	return true
}
