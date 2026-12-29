package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
)

type policyDraftRequest struct {
	VersionLabel     string
	SourceType       string
	SourceURL        string
	SourceDocument   string
	NormalizedPolicy json.RawMessage
	Ambiguities      json.RawMessage
}

func (d *policyDraftRequest) decode(w http.ResponseWriter, r *http.Request) error {
	return decodePolicyObject(w, r, map[string]any{
		"version_label": &d.VersionLabel, "source_type": &d.SourceType, "source_url": &d.SourceURL,
		"source_document": &d.SourceDocument, "normalized_policy": &d.NormalizedPolicy, "ambiguities": &d.Ambiguities,
	})
}

type policyDecisionRequest struct {
	Reason         string
	ExpectedStatus string
}

func (d *policyDecisionRequest) decode(w http.ResponseWriter, r *http.Request) error {
	return decodePolicyObject(w, r, map[string]any{"reason": &d.Reason, "expected_status": &d.ExpectedStatus})
}

// Use the company mutation cap and the global HTTP body wrapper. Require
// exactly one JSON object with exact, unique top-level field names. Decode
// policy content as opaque data, never as request-control fields or commands.
func decodePolicyObject(w http.ResponseWriter, r *http.Request, fields map[string]any) error {
	return decodeBoundedObject(w, r, maxCompanyMutationBodyBytes, fields)
}

func decodeBoundedObject(w http.ResponseWriter, r *http.Request, limit int64, fields map[string]any) error {
	if contentType := r.Header.Get("Content-Type"); contentType != "" {
		media, _, err := mime.ParseMediaType(contentType)
		if err != nil || media != "application/json" {
			return db.ErrPolicyInvalid
		}
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			return limit
		}
		return db.ErrPolicyInvalid
	}
	return decodeObjectFields(raw, fields)
}

func decodeObjectFields(raw []byte, fields map[string]any) error {
	if !utf8.Valid(raw) {
		return db.ErrPolicyInvalid
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return db.ErrPolicyInvalid
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return db.ErrPolicyInvalid
		}
		name, ok := key.(string)
		dst, known := fields[name]
		if !ok || !known || dec.Decode(dst) != nil {
			return db.ErrPolicyInvalid
		}
		delete(fields, name)
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return db.ErrPolicyInvalid
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return db.ErrPolicyInvalid
	}
	return nil
}

type policyMetadata struct {
	CompanyID       int64               `json:"company_id"`
	PolicyVersionID int64               `json:"policy_version_id"`
	Revision        int64               `json:"revision"`
	VersionLabel    string              `json:"version_label"`
	SourceType      string              `json:"source_type"`
	SourceURL       string              `json:"source_url,omitempty"`
	Status          string              `json:"status"`
	CreatedBy       string              `json:"created_by"`
	CreatedAt       time.Time           `json:"created_at"`
	ContentSHA256   string              `json:"content_sha256"`
	Decisions       []db.PolicyDecision `json:"decisions"`
}

type policyDetail struct {
	policyMetadata
	SourceDocument   string          `json:"source_document"`
	NormalizedPolicy json.RawMessage `json:"normalized_policy"`
	Ambiguities      json.RawMessage `json:"ambiguities"`
	ReviewRequired   bool            `json:"review_required,omitempty"`
}

func policyMetadataFor(v *db.PolicyVersion) policyMetadata {
	return policyMetadata{
		CompanyID: v.CompanyID, PolicyVersionID: v.PolicyVersionID, Revision: v.Revision,
		VersionLabel: v.VersionLabel, SourceType: v.SourceType, SourceURL: v.SourceURL, Status: v.Status,
		CreatedBy: v.CreatedBy, CreatedAt: v.CreatedAt, ContentSHA256: v.ContentSHA256, Decisions: v.Decisions,
	}
}
