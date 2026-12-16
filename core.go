package kasboek

import (
	_ "embed"
	"fmt"
	"sort"
	"strings"
)

// Accolade-style architecture: this package is the exact core (the
// Lexington slot) — model, validation, reports. CLI, TUI, GUI and the
// WASM/Pages build are thin frontends over it; none reimplements
// accounting. Reports leave as InQuire .dj (RenderDocument).

//go:embed web/index.html
var IndexHTML []byte

//go:embed sample.journal
var SampleJournal string

func CreditNormal(t string) bool {
	return t == "liability" || t == "equity" || t == "income"
}

// DisplayCents applies GnuCash sign display: credit-normal positive.
func (j *Journal) DisplayCents(path string, cents int64) int64 {
	for _, a := range j.Accounts {
		if a.Path == path && CreditNormal(a.Type) {
			return -cents
		}
	}
	return cents
}

func FmtCents(c int64) string            { return fmtCents(c) }
func ParseCents(s string) (int64, error) { return parseCents(s) }

type BalanceRow struct {
	Path     string `json:"path"`
	Type     string `json:"type"`
	Currency string `json:"currency"`
	Cents    int64  `json:"cents"`   // raw, debit positive
	Display  string `json:"display"` // GnuCash sign, formatted
}

type TxnRow struct {
	Date   string  `json:"date"`
	Desc   string  `json:"desc"`
	ID     string  `json:"id"`
	Splits []Split `json:"splits"`
}

type Summary struct {
	Accounts  int          `json:"accounts"`
	Txns      int          `json:"txns"`
	Period    [2]string    `json:"period"`
	Balances  []BalanceRow `json:"balances"`
	Register  []TxnRow     `json:"register"`
	Document  string       `json:"document"` // InQuire .dj source
	Canonical string       `json:"canonical"`
}

// Summarize is the one view-model every frontend renders.
func (j *Journal) Summarize() *Summary {
	lo, hi := j.period()
	s := &Summary{Accounts: len(j.Accounts), Txns: len(j.Txns),
		Period: [2]string{lo, hi}, Document: j.RenderDocument(), Canonical: j.Render()}
	bal := j.balancesByCurrency()
	types := map[string]string{}
	for _, a := range j.Accounts {
		types[a.Path] = a.Type
	}
	for path, byCur := range bal {
		for cur, cents := range byCur {
			s.Balances = append(s.Balances, BalanceRow{path, types[path], cur, cents,
				fmtCents(j.DisplayCents(path, cents))})
		}
	}
	sort.Slice(s.Balances, func(i, k int) bool {
		if s.Balances[i].Path != s.Balances[k].Path {
			return s.Balances[i].Path < s.Balances[k].Path
		}
		return s.Balances[i].Currency < s.Balances[k].Currency
	})
	txns := append([]Txn(nil), j.Txns...)
	sort.SliceStable(txns, func(i, k int) bool {
		if txns[i].Date != txns[k].Date {
			return txns[i].Date < txns[k].Date
		}
		return txns[i].ID() < txns[k].ID()
	})
	for _, t := range txns {
		s.Register = append(s.Register, TxnRow{t.Date, t.Desc, t.ID(), t.Splits})
	}
	return s
}

// Evaluate parses + validates journal text and returns the view-model.
// This is the entire WASM/GUI API surface.
func Evaluate(text string) (*Summary, error) {
	j, err := ParseJournal(text)
	if err != nil {
		return nil, err
	}
	return j.Summarize(), nil
}

// AppendSimple returns journal text with one balanced two-split
// transaction appended, validated as a whole before returning.
func AppendSimple(text, date, desc, debit, credit, amount, currency string) (string, error) {
	cents, err := parseCents(amount)
	if err != nil {
		return "", err
	}
	if cents <= 0 {
		return "", fmt.Errorf("amount must be positive")
	}
	if currency == "" {
		currency = "EUR"
	}
	out := strings.TrimRight(text, "\n") + fmt.Sprintf(
		"\n\n%s %s\n  %-32s %10s %s\n  %-32s %10s %s\n",
		date, desc, debit, fmtCents(cents), currency, credit, fmtCents(-cents), currency)
	if _, err := ParseJournal(out); err != nil {
		return "", err
	}
	return out, nil
}
