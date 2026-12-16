package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"kasboek"
)

func sampleJournal(t *testing.T) *kasboek.Journal {
	t.Helper()
	j, err := kasboek.ParseJournal(kasboek.SampleJournal)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestTUIBoardAndNavigation(t *testing.T) {
	s := newTUI(sampleJournal(t))
	out := s.render()
	for _, want := range []string{"Board", "Assets", "Expenses", "Assets:Bank:Checking"} {
		if !strings.Contains(out, want) {
			t.Errorf("board render missing %q", want)
		}
	}
	s.key('j')
	s.key('\r') // enter: register filtered to selected account
	if s.view != 2 || s.filter == "" {
		t.Fatalf("enter: view=%d filter=%q", s.view, s.filter)
	}
	if !strings.Contains(s.render(), s.filter) {
		t.Error("register does not show the filtered account")
	}
	s.key('a')
	s.key('4')
	if !strings.Contains(s.render(), "Kasboek report") {
		t.Error("report view is not the InQuire document")
	}
	s.key('q')
	if !s.quit {
		t.Error("q does not quit")
	}
}

func TestTUIPipedKeysExit(t *testing.T) {
	var out strings.Builder
	if err := runTUI(sampleJournal(t), strings.NewReader("2q"), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Balances") {
		t.Error("piped TUI never rendered balances")
	}
}

func TestGUIEvaluateAPI(t *testing.T) {
	h := guiHandler(kasboek.SampleJournal)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "kas") {
		t.Fatalf("index: %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Board") {
		t.Error("GUI has no board view")
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/evaluate",
		strings.NewReader(kasboek.SampleJournal)))
	var resp struct {
		OK      bool             `json:"ok"`
		Summary *kasboek.Summary `json:"summary"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || !resp.OK {
		t.Fatalf("evaluate: %v %s", err, rec.Body)
	}
	if resp.Summary.Txns != 6 {
		t.Errorf("txns = %d", resp.Summary.Txns)
	}
	// Unbalanced books are rejected by the GUI API, not rendered.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/evaluate",
		strings.NewReader("2026-12-02 X\n  Expenses:Food 10.00\n  Assets:Cash -9.99\n")))
	if !strings.Contains(rec.Body.String(), `"ok":false`) {
		t.Errorf("unbalanced accepted: %s", rec.Body)
	}
}
