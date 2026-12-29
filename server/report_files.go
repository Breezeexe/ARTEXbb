package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/outputguard"
)

const (
	reportDownload           = "GET " + reportResource + "/download"
	reportAttachments        = reportResource + "/attachments"
	reportAttachmentList     = "GET " + reportAttachments
	reportAttachmentUpload   = "POST " + reportAttachments
	reportAttachmentDownload = "GET " + reportAttachments + "/{attachmentID}"
	maxReportAttachment      = 32 << 20
)

// Filenames are labels, never filesystem paths. All attachment content is
// opaque and downloaded as octet-stream, regardless of the supplied MIME type.
func validReportFilename(name string) bool {
	if !utf8.ValidString(name) || len(name) > 255 || strings.TrimSpace(name) != name ||
		strings.ContainsAny(name, `/\:`) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".avif", ".bmp", ".tif", ".tiff", ".heic", ".heif", ".svg", ".ico", ".jfif", ".apng",
		".mp4", ".m4v", ".webm", ".mov", ".avi", ".mkv", ".mpeg", ".mpg", ".ogv", ".wmv", ".3gp",
		".txt", ".md", ".pdf", ".csv", ".log", ".json", ".doc", ".docx", ".odt", ".xls", ".xlsx", ".ods", ".ppt", ".pptx", ".rtf":
		return true
	}
	return false
}

func readReportAttachment(w http.ResponseWriter, r *http.Request) (string, []byte, error) {
	const bodyLimit = maxReportAttachment + (64 << 10)
	if r.ContentLength > bodyLimit {
		return "", nil, &http.MaxBytesError{Limit: bodyLimit}
	}
	media, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "multipart/form-data" || params["boundary"] == "" {
		return "", nil, db.ErrPolicyInvalid
	}
	body := http.MaxBytesReader(w, r.Body, bodyLimit)
	reader := multipart.NewReader(body, params["boundary"])
	part, err := reader.NextRawPart()
	if err != nil || part.Header.Get("Content-Transfer-Encoding") != "" {
		return "", nil, db.ErrPolicyInvalid
	}
	// Part.FileName strips path components, hiding invalid input.
	disposition, fields, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
	if err != nil || disposition != "form-data" || fields["name"] != "file" || !validReportFilename(fields["filename"]) {
		return "", nil, db.ErrPolicyInvalid
	}
	data, err := io.ReadAll(io.LimitReader(part, maxReportAttachment+1))
	if err != nil || len(data) == 0 {
		return "", nil, db.ErrPolicyInvalid
	}
	if len(data) > maxReportAttachment {
		return "", nil, &http.MaxBytesError{Limit: maxReportAttachment}
	}
	if _, err := reader.NextRawPart(); err != io.EOF {
		return "", nil, db.ErrPolicyInvalid
	}
	// MIME EOF can precede HTTP EOF. MaxBytesReader retains transport
	// errors even when the multipart parser buffered the last read.
	if _, err := io.Copy(io.Discard, body); err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			return "", nil, limit
		}
		return "", nil, db.ErrPolicyInvalid
	}
	if sensitiveAttachment(fields["filename"], data) {
		return "", nil, outputguard.ErrSensitive
	}
	return fields["filename"], data, nil
}

// Never rewrite file bytes. Check text regardless of filename or MIME type;
// binary image/video contents are opaque to the workspace.
func sensitiveAttachment(name string, data []byte) bool {
	if outputguard.Redact(name) != name {
		return true
	}
	// Do not treat unreadable text (including UTF-16 with or without a
	// BOM) as an opaque media file. A text upload must be inspectable.
	switch strings.ToLower(path.Ext(name)) {
	case ".txt", ".md", ".csv", ".log", ".json", ".svg", ".rtf":
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return true
		}
	}
	if bytes.HasPrefix(data, []byte{0xff, 0xfe}) || bytes.HasPrefix(data, []byte{0xfe, 0xff}) {
		return true
	}
	return utf8.Valid(data) && outputguard.SensitiveRecord(string(data))
}

func (s *Server) reportFile(w http.ResponseWriter, r *http.Request) {
	p, ok := s.programOperator(w, r)
	if !ok {
		return
	}
	companyID, validOwner := pathInt(r, "companyID")
	reportID, validReport := pathInt(r, "reportID")
	if !validOwner || companyID <= 0 || !validReport || reportID <= 0 || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "Invalid report request")
		return
	}

	attachmentID, validAttachment := pathInt(r, "attachmentID")
	if r.Pattern == reportAttachmentDownload && (!validAttachment || attachmentID <= 0) {
		writeErr(w, http.StatusBadRequest, "Invalid attachment ID")
		return
	}

	// Read the entire multipart request before taking operator/session locks.
	var filename string
	var data []byte
	var inputErr error
	if r.Pattern == reportAttachmentUpload {
		filename, data, inputErr = readReportAttachment(w, r)
	}
	// Select the response alongside its query, but send it only after
	// the transaction and the final session check have succeeded.
	var respond func()
	err := s.m.pg.WithReportOperator(r.Context(), p.UserID, p.SessionID, companyID, func(store *db.ReportStore) error {
		switch r.Pattern {
		case reportDownload:
			report, err := store.Get(reportID)
			respond = func() {
				w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
				w.Header().Set("X-Report-Revision", strconv.FormatInt(report.Revision, 10))
				w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="report-%d.md"`, report.ID))
				_, _ = io.WriteString(w, report.Markdown)
			}
			return err
		case reportAttachmentList:
			files, err := store.ListAttachments(reportID)
			for i := range files {
				files[i].Filename = outputguard.Redact(files[i].Filename)
			}
			respond = func() { writeJSON(w, http.StatusOK, files) }
			return err
		case reportAttachmentUpload:
			if inputErr != nil {
				return inputErr
			}
			file, err := store.AddAttachment(reportID, filename, data)
			respond = func() { writeJSON(w, http.StatusCreated, file) }
			return err
		case reportAttachmentDownload:
			name, content, err := store.DownloadAttachment(reportID, attachmentID)
			if err == nil && sensitiveAttachment(name, content) {
				return outputguard.ErrSensitive
			}
			respond = func() {
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
				_, _ = w.Write(content)
			}
			return err
		default:
			return db.ErrPolicyInvalid
		}
	})
	if rejectSensitiveContent(w, r, companyID, err) {
		return
	}
	switch {
	case errors.Is(err, db.ErrPolicyInvalid):
		writeErr(w, http.StatusBadRequest, "Invalid report attachment")
	case errors.Is(err, db.ErrReportNotFound):
		writeErr(w, http.StatusNotFound, "Report or file not found")
	case err != nil:
		writeCompanyPolicyError(w, err)
	default:
		respond()
	}
}
