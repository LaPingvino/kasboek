package kasboek

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Exact model, InQuire-style: a plain-text journal is the editable source,
// parsed into a typed model, validated, and only then written to Dolt.
// Amounts are integer minor units (cents). Never floats, anywhere.

type Account struct {
	Path     string // Assets:Bank:Checking
	Type     string // asset|liability|equity|income|expense
	Currency string
}

type Split struct {
	Account  string
	Cents    int64 // debit positive, credit negative (GnuCash sign convention)
	Currency string
	Memo     string
}

type Txn struct {
	Date   string // YYYY-MM-DD
	Desc   string
	Splits []Split
}

// ID is a content hash: the same transaction entered/imported on two
// devices gets the same ID, so a Dolt merge dedupes instead of doubling.
func (t Txn) ID() string {
	parts := make([]string, len(t.Splits))
	for i, s := range t.Splits {
		parts[i] = fmt.Sprintf("%s|%d|%s|%s", s.Account, s.Cents, s.Currency, s.Memo)
	}
	sort.Strings(parts)
	h := sha256.Sum256([]byte(t.Date + "|" + t.Desc + "|" + strings.Join(parts, ";")))
	return hex.EncodeToString(h[:8])
}

type Journal struct {
	Accounts []Account
	Txns     []Txn
}

var rootTypes = map[string]string{
	"Assets": "asset", "Liabilities": "liability", "Equity": "equity",
	"Income": "income", "Expenses": "expense",
}

func inferType(path string) (string, bool) {
	root, _, _ := strings.Cut(path, ":")
	t, ok := rootTypes[root]
	return t, ok
}

// parseCents parses "42.17", "-1000", "0.5" exactly. Rejects >2 decimals.
func parseCents(s string) (int64, error) {
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(strings.TrimPrefix(s, "-"), "+")
	whole, frac, hasFrac := strings.Cut(s, ".")
	if whole == "" || (hasFrac && (len(frac) == 0 || len(frac) > 2)) {
		return 0, fmt.Errorf("bad amount %q", s)
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("bad amount %q", s)
	}
	var f int64
	if hasFrac {
		if len(frac) == 1 {
			frac += "0"
		}
		if f, err = strconv.ParseInt(frac, 10, 64); err != nil {
			return 0, fmt.Errorf("bad amount %q", s)
		}
	}
	c := w*100 + f
	if neg {
		c = -c
	}
	return c, nil
}

func fmtCents(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	return fmt.Sprintf("%s%d.%02d", sign, c/100, c%100)
}

// Journal format:
//
//	account Assets:Bank:Checking asset EUR     (optional; type inferred from root)
//	2026-12-02 Groceries
//	  Expenses:Food:Groceries   42.17
//	  Assets:Bank:Checking     -42.17
//
// Split lines may carry a currency and a memo:  10.00 USD ; taxi
func ParseJournal(text string) (*Journal, error) {
	j := &Journal{}
	seen := map[string]bool{}
	var cur *Txn
	flush := func() {
		if cur != nil {
			j.Txns = append(j.Txns, *cur)
			cur = nil
		}
	}
	for n, raw := range strings.Split(text, "\n") {
		line := strings.TrimRight(raw, " \t\r")
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			flush()
			continue
		}
		if strings.HasPrefix(trim, "account ") {
			flush()
			f := strings.Fields(trim)
			if len(f) < 2 || len(f) > 4 {
				return nil, fmt.Errorf("line %d: account <path> [type] [currency]", n+1)
			}
			a := Account{Path: f[1], Currency: "EUR"}
			if t, ok := inferType(a.Path); ok {
				a.Type = t
			}
			if len(f) >= 3 {
				a.Type = f[2]
			}
			if len(f) == 4 {
				a.Currency = f[3]
			}
			if a.Type == "" {
				return nil, fmt.Errorf("line %d: cannot infer type of %s, declare it", n+1, a.Path)
			}
			if !seen[a.Path] {
				seen[a.Path] = true
				j.Accounts = append(j.Accounts, a)
			}
			continue
		}
		if len(line) > 0 && line[0] != ' ' && line[0] != '\t' {
			flush()
			date, desc, _ := strings.Cut(trim, " ")
			if _, err := time.Parse("2006-01-02", date); err != nil {
				return nil, fmt.Errorf("line %d: expected YYYY-MM-DD description", n+1)
			}
			cur = &Txn{Date: date, Desc: strings.TrimSpace(desc)}
			continue
		}
		if cur == nil {
			return nil, fmt.Errorf("line %d: split outside transaction", n+1)
		}
		body, memo, _ := strings.Cut(trim, ";")
		f := strings.Fields(body)
		if len(f) < 2 || len(f) > 3 {
			return nil, fmt.Errorf("line %d: <account> <amount> [currency] [; memo]", n+1)
		}
		cents, err := parseCents(f[1])
		if err != nil {
			return nil, fmt.Errorf("line %d: %v", n+1, err)
		}
		s := Split{Account: f[0], Cents: cents, Currency: "EUR", Memo: strings.TrimSpace(memo)}
		if len(f) == 3 {
			s.Currency = f[2]
		}
		cur.Splits = append(cur.Splits, s)
		if !seen[s.Account] {
			t, ok := inferType(s.Account)
			if !ok {
				return nil, fmt.Errorf("line %d: cannot infer type of %s, declare it with 'account'", n+1, s.Account)
			}
			seen[s.Account] = true
			j.Accounts = append(j.Accounts, Account{Path: s.Account, Type: t, Currency: s.Currency})
		}
	}
	flush()
	if err := j.Validate(); err != nil {
		return nil, err
	}
	return j, nil
}

func (j *Journal) Validate() error {
	for _, t := range j.Txns {
		if len(t.Splits) < 2 {
			return fmt.Errorf("%s %s: needs at least 2 splits", t.Date, t.Desc)
		}
		sums := map[string]int64{}
		for _, s := range t.Splits {
			sums[s.Currency] += s.Cents
		}
		for cur, sum := range sums {
			if sum != 0 {
				return fmt.Errorf("%s %s: unbalanced in %s by %s", t.Date, t.Desc, cur, fmtCents(sum))
			}
		}
	}
	return nil
}

// Balances returns signed cents per account (debit positive).
func (j *Journal) Balances() map[string]int64 {
	b := map[string]int64{}
	for _, t := range j.Txns {
		for _, s := range t.Splits {
			b[s.Account] += s.Cents
		}
	}
	return b
}

// Render writes the canonical text form; parse(render(j)) == j.
func (j *Journal) Render() string {
	var b strings.Builder
	accts := append([]Account(nil), j.Accounts...)
	sort.Slice(accts, func(i, k int) bool { return accts[i].Path < accts[k].Path })
	for _, a := range accts {
		fmt.Fprintf(&b, "account %s %s %s\n", a.Path, a.Type, a.Currency)
	}
	txns := append([]Txn(nil), j.Txns...)
	sort.SliceStable(txns, func(i, k int) bool {
		if txns[i].Date != txns[k].Date {
			return txns[i].Date < txns[k].Date
		}
		return txns[i].ID() < txns[k].ID()
	})
	for _, t := range txns {
		fmt.Fprintf(&b, "\n%s %s\n", t.Date, t.Desc)
		for _, s := range t.Splits {
			fmt.Fprintf(&b, "  %-32s %10s %s", s.Account, fmtCents(s.Cents), s.Currency)
			if s.Memo != "" {
				fmt.Fprintf(&b, " ; %s", s.Memo)
			}
			b.WriteByte('\n')
		}
	}
	return b.String()
}
