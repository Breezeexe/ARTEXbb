package server

import (
	"fmt"
	"strings"
	"testing"
)

type templateResponse struct {
	CompanyID int64  `json:"company_id"`
	Revision  int64  `json:"revision"`
	Selected  string `json:"selected"`
	Universal string `json:"universal"`
	Platform  string `json:"platform"`
	Custom    string `json:"custom"`
}

func templatesPath(company int64) string {
	return fmt.Sprintf("/api/companies/%d/report-templates", company)
}

func TestReportTemplatesPreview(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	for _, id := range []int64{f.company, f.other} {
		got := readPolicyResponse[templateResponse](t, f.expect(t, 200, "GET", templatesPath(id), ""))
		if got.CompanyID != id || got.Revision != 0 || got.Selected != "universal" || got.Custom != "" ||
			!strings.Contains(got.Universal, "## Описание") || !strings.Contains(got.Platform, "## Сводка") ||
			strings.Count(got.Universal, "{{report}}") != 1 || strings.Count(got.Platform, "{{report}}") != 1 {
			t.Fatalf("unexpected template preview: %+v", got)
		}
		if rows := readPolicyResponse[[]reportResponse](t, f.expect(t, 200, "GET", reportsPath(id), "")); len(rows) != 0 {
			t.Fatal("preview created a document")
		}
	}
}

func TestReportTemplatesProgramChoice(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	a, b := templatesPath(f.company), templatesPath(f.other)
	read := func(path string) templateResponse {
		t.Helper()
		return readPolicyResponse[templateResponse](t, f.expect(t, 200, "GET", path, ""))
	}
	const custom = "## Только для А\r\n\r\n{{report}}\n\n## Замечания  \n"
	const save = `{"expected_revision":0,"selected":"custom","custom":"## Только для А\r\n\r\n{{report}}\n\n## Замечания  \n"}`
	want := read(a)
	want.Selected, want.Custom, want.Revision = "custom", custom, 1
	if got := readPolicyResponse[templateResponse](t, f.expect(t, 200, "PUT", a, save)); got != want {
		t.Fatalf("saved template: %+v", got)
	}
	f.expect(t, 409, "PUT", a, `{"expected_revision":0,"selected":"platform","custom":""}`)
	f.expect(t, 409, "PUT", b, `{"expected_revision":1,"selected":"universal","custom":""}`)
	if got := read(b); got.CompanyID != f.other || got.Selected != "universal" || got.Custom != "" ||
		got.Revision != 0 || got.Platform != want.Platform || got.Universal != want.Universal {
		t.Fatalf("unexpected templates in B: %+v", got)
	}
	for _, body := range []string{
		`{"expected_revision":1,"selected":"custom","custom":"   "}`,
		`{"expected_revision":1,"selected":"custom","custom":"{{report}}{{report}}"}`,
		`{"expected_revision":1,"selected":"other","custom":"x"}`,
		`{"expected_revision":1,"selected":"platform","custom":"x","company_id":2}`,
		`{"expected_revision":1,"selected":"platform","custom":"x","status":"ready"}`,
		`{"expected_revision":1,"selected":"platform","custom":"x","universal":"y"}`,
		`{"expected_revision":1,"selected":"platform","custom":"\ud800"}`,
		`{"expected_revision":1,"selected":"platform","custom":null}`,
		`{"selected":"platform","custom":""}`,
	} {
		f.expect(t, 400, "PUT", a, body)
	}
	if got := read(a); got != want {
		t.Fatalf("choice changed on rejected write: %+v", got)
	}
	if rows := readPolicyResponse[[]reportResponse](t, f.expect(t, 200, "GET", reportsPath(f.company), "")); len(rows) != 0 {
		t.Fatal("saving a template created a report")
	}
	assertPolicyResponse(t, f.request("GET", a, "", "", nil), 401)
	assertPolicyResponse(t, f.request("PUT", a, "", save, nil), 401)
	f.exec(t, "UPDATE public.user_sessions SET revoked_at=now()")
	f.expect(t, 401, "GET", a, "")
	f.expect(t, 401, "PUT", a, save)
}
