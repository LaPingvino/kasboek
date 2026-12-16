package kasboek

import "testing"

const sample = `
2026-12-01 Opening balances
  Assets:Bank:Checking   1000.00
  Equity:Opening        -1000.00

2026-12-02 Groceries
  Expenses:Food:Groceries  42.17
  Assets:Bank:Checking    -42.17

2026-12-03 Salary
  Assets:Bank:Checking    2000.00
  Income:Salary          -2000.00
`

func TestParseAndBalance(t *testing.T) {
	j, err := ParseJournal(sample)
	if err != nil {
		t.Fatal(err)
	}
	if got := j.Balances()["Assets:Bank:Checking"]; got != 295783 {
		t.Errorf("checking = %d cents, want 295783", got)
	}
}

func TestUnbalancedFails(t *testing.T) {
	_, err := ParseJournal("2026-12-02 X\n  Expenses:Food 10.00\n  Assets:Cash -9.99\n")
	if err == nil {
		t.Fatal("unbalanced transaction accepted")
	}
}

func TestPerCurrencyBalance(t *testing.T) {
	// Balanced in total, not per currency: must fail.
	_, err := ParseJournal("2026-12-02 X\n  Expenses:Food 10.00 USD\n  Assets:Cash -10.00 EUR\n")
	if err == nil {
		t.Fatal("cross-currency imbalance accepted")
	}
}

func TestRoundTrip(t *testing.T) {
	j, err := ParseJournal(sample)
	if err != nil {
		t.Fatal(err)
	}
	j2, err := ParseJournal(j.Render())
	if err != nil {
		t.Fatal(err)
	}
	if len(j2.Txns) != len(j.Txns) {
		t.Fatalf("txns %d != %d", len(j2.Txns), len(j.Txns))
	}
	for i := range j.Txns {
		found := false
		for _, t2 := range j2.Txns {
			if t2.ID() == j.Txns[i].ID() {
				found = true
			}
		}
		if !found {
			t.Errorf("txn %s lost in round-trip", j.Txns[i].Desc)
		}
	}
}

func TestContentHashStableAcrossSplitOrder(t *testing.T) {
	a, _ := ParseJournal(sample)
	b, _ := ParseJournal("2026-12-02 Groceries\n  Assets:Bank:Checking -42.17\n  Expenses:Food:Groceries 42.17\n")
	if a.Txns[1].ID() != b.Txns[0].ID() {
		t.Error("same transaction, different split order, different ID: merge would duplicate")
	}
}

func TestParseCentsExact(t *testing.T) {
	for in, want := range map[string]int64{"42.17": 4217, "-1000": -100000, "0.5": 50, "0.05": 5} {
		got, err := parseCents(in)
		if err != nil || got != want {
			t.Errorf("parseCents(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	if _, err := parseCents("1.234"); err == nil {
		t.Error("3-decimal amount accepted")
	}
}
