package server

import (
	"errors"
	"log"
	"net/http"

	"github.com/Autumn-27/artex/internal/outputguard"
)

// Only log the registered route, not a path, query, body or storage error
// supplied by the request. The log sink timestamps the event.
func rejectSensitiveContent(w http.ResponseWriter, r *http.Request, companyID int64, err error) bool {
	if !errors.Is(err, outputguard.ErrSensitive) {
		return false
	}
	log.Printf("[audit] action=%q program=%d reason=sensitive_content", r.Pattern, companyID)
	writeErr(w, http.StatusBadRequest, "Remove credentials before saving or downloading this content")
	return true
}
