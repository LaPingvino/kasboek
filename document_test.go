package kasboek

import (
	"strings"
	"testing"
)

func TestDocumentTotalsAndCheck(t *testing.T) {
	j, err := ParseJournal(sample)
	if err != nil {
		t.Fatal(err)
	}
	doc := j.RenderDocument()
	// Checking 2957.83 asset; salary 2000 income; groceries 42.17 expense;
	// net 1957.83 = assets 2957.83 - equity 1000.00.
	for _, want := range []string{
		"# Kasboek report", "## EUR",
		"| Assets:Bank:Checking | 2957.83 |",
		"| Income:Salary | 2000.00 |",
		"Net income 1957.83 EUR",
		"the book balances.",
		"| 2026-12-02 | Groceries | Expenses:Food:Groceries | 42.17 | EUR |",
		"| 2026-12-03 | Salary | Income:Salary | -2000.00 | EUR |", // raw sign: txn sums to zero
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("document missing %q", want)
		}
	}
}

func TestDocumentEscapesMarkup(t *testing.T) {
	j, err := ParseJournal("2026-12-02 A|B *sale* [x]\n  Expenses:Food 10.00\n  Assets:Cash -10.00\n")
	if err != nil {
		t.Fatal(err)
	}
	doc := j.RenderDocument()
	if !strings.Contains(doc, `A\|B \*sale\* \[x\]`) {
		t.Errorf("description not escaped for Djot tables:\n%s", doc)
	}
}

func TestDocumentPerCurrency(t *testing.T) {
	j, err := ParseJournal(`
2026-12-02 Taxi
  Expenses:Transport 10.00 USD
  Assets:Cash -10.00 USD
2026-12-03 Food
  Expenses:Food 5.00 EUR
  Assets:Cash -5.00 EUR
`)
	if err != nil {
		t.Fatal(err)
	}
	doc := j.RenderDocument()
	if !strings.Contains(doc, "## EUR") || !strings.Contains(doc, "## USD") {
		t.Errorf("currencies not reported separately:\n%s", doc)
	}
	if strings.Contains(doc, "15.00") {
		t.Error("currencies were added together")
	}
}
