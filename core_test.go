package kasboek

import (
	"strings"
	"testing"
)

func TestEvaluateSample(t *testing.T) {
	s, err := Evaluate(SampleJournal)
	if err != nil {
		t.Fatal(err)
	}
	if s.Txns != 6 || len(s.Balances) == 0 {
		t.Fatalf("summary = %+v", s)
	}
	if !strings.Contains(s.Document, "Kasboek report") {
		t.Error("summary carries no InQuire .dj document")
	}
	// Board data: every balance row is typed for a board column.
	for _, b := range s.Balances {
		if b.Type == "" || b.Display == "" {
			t.Errorf("untyped balance row %+v", b)
		}
	}
}

func TestEvaluateRejectsUnbalanced(t *testing.T) {
	if _, err := Evaluate("2026-12-02 X\n  Expenses:Food 10.00\n  Assets:Cash -9.99\n"); err == nil {
		t.Fatal("unbalanced journal evaluated ok: GUI/WASM would show wrong books")
	}
}

func TestAppendSimple(t *testing.T) {
	out, err := AppendSimple(SampleJournal, "2026-12-08", "Coffee",
		"Expenses:Food:Coffee", "Assets:Cash", "3.50", "EUR")
	if err != nil {
		t.Fatal(err)
	}
	j, err := ParseJournal(out)
	if err != nil {
		t.Fatal(err)
	}
	if got := j.Balances()["Assets:Cash"]; got != 5000-1830-350 {
		t.Errorf("cash = %d, want %d", got, 5000-1830-350)
	}
	if _, err := AppendSimple(SampleJournal, "2026-12-08", "X",
		"Expenses:Food", "Assets:Cash", "-1.00", "EUR"); err == nil {
		t.Error("negative amount accepted")
	}
}
