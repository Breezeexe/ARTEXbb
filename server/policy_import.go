package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type policyDocumentPreview struct {
	CompanyID      int64  `json:"company_id"`
	SourceType     string `json:"source_type"`
	SourceDocument string `json:"source_document"`
}

// Preview is stateless. Saving the reviewed text is a separate, authorized
// draft creation; neither the original file nor a pending revision is stored.
func writePolicyPreview(w http.ResponseWriter, r *http.Request, companyID int64, input []byte) {
	media, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	kind := map[string]string{"text/plain": "txt", "text/markdown": "markdown", "application/pdf": "pdf"}[media]
	charset := params["charset"]
	if err != nil || kind == "" || (charset != "" && !strings.EqualFold(charset, "utf-8")) {
		writeErr(w, http.StatusUnsupportedMediaType, "Expected PDF or UTF-8 Markdown or TXT")
		return
	}

	input = bytes.TrimPrefix(input, []byte("\xef\xbb\xbf"))
	isPDF := bytes.HasPrefix(input, []byte("%PDF-"))
	if (kind == "pdf") != isPDF || (isPDF && !bytes.HasSuffix(bytes.TrimSpace(input), []byte("%%EOF"))) {
		writeErr(w, http.StatusUnprocessableEntity, "Invalid PDF or mismatched document format")
		return
	}
	extracted := input
	if isPDF {
		extracted, err = extractRulesPDF(r.Context(), input)
		if errors.Is(err, exec.ErrNotFound) {
			writeErr(w, http.StatusNotImplemented, "Local PDF reader unavailable")
			return
		}
		if errors.Is(err, errPDFBusy) {
			writeErr(w, http.StatusServiceUnavailable, "PDF reader busy")
			return
		}
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			writeCompanyPolicyError(w, err)
			return
		}
	}

	text := string(extracted)
	if err != nil || !utf8.ValidString(text) || !readableRules(text) {
		writeErr(w, http.StatusUnprocessableEntity, "Expected readable UTF-8 text or a PDF with a text layer")
		return
	}

	// Match JSON.stringify for the minimal draft. Go's json.Marshal also
	// escapes HTML characters, which would overcount ordinary Markdown.
	size := len(`{"source_type":"","source_document":"","normalized_policy":{}}`) + len(kind) + len(text)
	for _, escaped := range []string{"\r", "\n", "\t", `"`, `\`} {
		size += strings.Count(text, escaped)
	}
	if size > maxCompanyMutationBodyBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, "Extracted text exceeds the draft limit")
		return
	}
	writeJSON(w, http.StatusOK, policyDocumentPreview{companyID, kind, text})
}

func readableRules(text string) bool {
	visible := false
	for _, r := range text {
		if unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r' {
			return false
		}
		if r != utf8.RuneError && unicode.IsGraphic(r) && !unicode.IsSpace(r) {
			visible = true
		}
	}
	return visible
}

var (
	pdfReaders = make(chan struct{}, 2)
	errPDFBusy = errors.New("PDF reader busy")
)

// Poppler can recover partial text and exit successfully despite syntax
// errors. Remember the diagnostic, not its potentially sensitive contents.
type pdfDiagnostics bool

func (d *pdfDiagnostics) Write(p []byte) (int, error) {
	*d = true
	return len(p), nil
}

// Run the local reader on stdin, never a user-supplied path. Keep file data,
// process environment and parser diagnostics out of logs and API errors.
func extractRulesPDF(parent context.Context, data []byte) ([]byte, error) {
	select {
	case pdfReaders <- struct{}{}:
		defer func() { <-pdfReaders }()
	default:
		return nil, errPDFBusy
	}
	reader, err := exec.LookPath("pdftotext")
	if err != nil {
		return nil, err
	}
	args := []string{"-layout", "-enc", "UTF-8", "-eol", "unix", "-", "-"}
	if runtime.GOOS == "linux" {
		// Limit the parser itself, not just the size of its compressed input.
		args = append([]string{"--as=536870912", "--core=0", "--", reader}, args...)
		reader = "prlimit"
		if os.Geteuid() == 0 {
			args = append([]string{"--no-new-privs", "--reuid=65534", "--regid=65534", "--clear-groups", "--", reader}, args...)
			reader = "setpriv"
		}
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, reader, args...)
	cmd.Dir = "/"
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/bin:/bin"}
	cmd.Stdin = bytes.NewReader(data)
	var diagnostics pdfDiagnostics
	cmd.Stderr = &diagnostics
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	out, err := io.ReadAll(io.LimitReader(stdout, maxCompanyMutationBodyBytes+1))
	if len(out) > maxCompanyMutationBodyBytes {
		cancel()
		_ = cmd.Wait()
		return nil, &http.MaxBytesError{Limit: maxCompanyMutationBodyBytes}
	}
	if err := errors.Join(err, cmd.Wait()); err != nil {
		return nil, err
	}
	if diagnostics {
		return nil, errors.New("PDF reader reported a damaged document")
	}
	// Poppler separates pages with a form feed, including the final page.
	return bytes.ReplaceAll(bytes.TrimSuffix(out, []byte("\f")), []byte("\f"), []byte("\n")), nil
}
