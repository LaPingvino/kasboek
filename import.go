package kasboek

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Import plug: bank exports and other people's formats in, exact
// kasboek journal out. No vendor integrations: a statement file plus
// (optionally) a small mapping/rules file is the whole interface, and
// content-hash IDs make re-importing overlapping statements a no-op.
//
// Supported: kasboek .journal, CSV/TSV (generic bank export, EU or US
// numbers/dates, amount or debit/credit columns), OFX/QFX, QIF,
// MT940, CAMT.053 XML, and JSON (array of transactions, simple or
// with explicit splits).
//
// Bank-statement convention: a positive amount is money into Account
// (debit Account, credit counterpart); negative is money out. The
// counterpart is, in order: a per-row account/category from the file,
// the first matching Rule, Options.Counterpart, or
// Income:Uncategorized / Expenses:Uncategorized by sign.

type ImportRule struct {
	Match   string `json:"match"`   // case-insensitive substring of the description
	Account string `json:"account"` // counterpart account path
}

// ImportMapping names the CSV columns to use, for banks whose headers
// the autodetection does not recognise. Values are header names
// (case-insensitive) or 1-based column numbers as strings ("3").
type ImportMapping struct {
	Date        string       `json:"date,omitempty"`
	Description string       `json:"description,omitempty"`
	Amount      string       `json:"amount,omitempty"`
	Debit       string       `json:"debit,omitempty"`
	Credit      string       `json:"credit,omitempty"`
	Account     string       `json:"account,omitempty"` // counterpart account per row
	Currency    string       `json:"currency,omitempty"`
	Reference   string       `json:"reference,omitempty"`
	Delimiter   string       `json:"delimiter,omitempty"`   // ",", ";", "\t", "|"
	DateFormat  string       `json:"date_format,omitempty"` // Go layout, e.g. "02/01/2006"
	SkipRows    int          `json:"skip_rows,omitempty"`   // junk rows before the header
	NoHeader    bool         `json:"no_header,omitempty"`   // columns are numbers in the mapping
	Rules       []ImportRule `json:"rules,omitempty"`
}

type ImportOptions struct {
	Format      string // auto|journal|csv|ofx|qif|mt940|camt|json
	Account     string // bank account path (default Assets:Bank:Checking)
	Counterpart string // default counterpart account (else by sign)
	Currency    string // default EUR
	Mapping     *ImportMapping
	Rules       []ImportRule
}

func (o *ImportOptions) defaults() {
	if o.Account == "" {
		o.Account = "Assets:Bank:Checking"
	}
	if o.Currency == "" {
		o.Currency = "EUR"
	}
	if o.Mapping != nil && len(o.Rules) == 0 {
		o.Rules = o.Mapping.Rules
	}
}

// DetectImportFormat sniffs by extension first, then content.
func DetectImportFormat(name string, data []byte) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".journal":
		return "journal"
	case ".csv", ".tsv":
		return "csv"
	case ".ofx", ".qfx":
		return "ofx"
	case ".qif":
		return "qif"
	case ".sta", ".mt940", ".940":
		return "mt940"
	case ".xml":
		return "camt"
	case ".json":
		return "json"
	}
	s := strings.TrimSpace(string(data))
	switch {
	case strings.HasPrefix(s, "{") || strings.HasPrefix(s, "["):
		// JSON, unless it is a journal (journals never start with a brace).
		if json.Valid(data) {
			return "json"
		}
	case strings.Contains(s, "<OFX") || strings.Contains(s, "OFXHEADER"):
		return "ofx"
	case strings.HasPrefix(s, "!Type:") || strings.Contains(s, "\n!Type:"):
		return "qif"
	case strings.Contains(s, ":61:") && strings.Contains(s, ":20:"):
		return "mt940"
	case strings.Contains(s, "<Document") && strings.Contains(s, "BkToCstmrStmt"):
		return "camt"
	case strings.Contains(s, "\n  ") || strings.HasPrefix(s, "account "):
		return "journal"
	}
	return "csv"
}

// ParseImport converts an export file into a validated Journal.
func ParseImport(name string, data []byte, opts ImportOptions) (*Journal, error) {
	opts.defaults()
	format := strings.ToLower(opts.Format)
	if format == "" || format == "auto" {
		format = DetectImportFormat(name, data)
	}
	var (
		j   *Journal
		err error
	)
	switch format {
	case "journal":
		j, err = ParseJournal(string(data))
	case "csv", "tsv":
		j, err = importCSV(data, &opts)
	case "ofx", "qfx":
		j, err = importOFX(data, &opts)
	case "qif":
		j, err = importQIF(data, &opts)
	case "mt940":
		j, err = importMT940(data, &opts)
	case "camt", "camt053", "xml":
		j, err = importCAMT(data, &opts)
	case "json":
		j, err = importJSON(data, &opts)
	default:
		return nil, fmt.Errorf("unknown import format %q (journal|csv|ofx|qif|mt940|camt|json)", opts.Format)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", format, err)
	}
	if err := j.Validate(); err != nil {
		return nil, err
	}
	return j, nil
}

// --- shared helpers ---

type bankEntry struct {
	Date      string
	Desc      string
	Cents     int64 // signed, from the bank account's point of view
	Currency  string
	Reference string
	Category  string // counterpart hint from the file, may be ""
	Account   string // bank account override for this row, may be ""
	debit     bool   // CAMT: CdtDbtInd seen before Amt
}

func (o *ImportOptions) counterpart(e bankEntry) string {
	if e.Category != "" {
		return sanitizeAccount(e.Category, e.Cents)
	}
	low := strings.ToLower(e.Desc)
	for _, r := range o.Rules {
		if r.Match != "" && strings.Contains(low, strings.ToLower(r.Match)) {
			return r.Account
		}
	}
	if o.Counterpart != "" {
		return o.Counterpart
	}
	if e.Cents >= 0 {
		return "Income:Uncategorized"
	}
	return "Expenses:Uncategorized"
}

func entriesToJournal(entries []bankEntry, o *ImportOptions) (*Journal, error) {
	j := &Journal{}
	seen := map[string]bool{}
	addAccount := func(path, currency string) error {
		if seen[path] {
			return nil
		}
		t, ok := inferType(path)
		if !ok {
			return fmt.Errorf("cannot infer type of account %q (start it with Assets:/Liabilities:/Equity:/Income:/Expenses:)", path)
		}
		seen[path] = true
		j.Accounts = append(j.Accounts, Account{Path: path, Type: t, Currency: currency})
		return nil
	}
	for _, e := range entries {
		if e.Cents == 0 {
			continue
		}
		cur := e.Currency
		if cur == "" {
			cur = o.Currency
		}
		desc := cleanDesc(e.Desc)
		if desc == "" {
			desc = "Bank transaction"
		}
		cp := o.counterpart(e)
		bank := o.Account
		if e.Account != "" {
			bank = e.Account
		}
		memo := ""
		if e.Reference != "" {
			memo = "ref:" + cleanDesc(e.Reference)
		}
		if err := addAccount(bank, cur); err != nil {
			return nil, err
		}
		if err := addAccount(cp, cur); err != nil {
			return nil, err
		}
		j.Txns = append(j.Txns, Txn{Date: e.Date, Desc: desc, Splits: []Split{
			{Account: bank, Cents: e.Cents, Currency: cur, Memo: memo},
			{Account: cp, Cents: -e.Cents, Currency: cur},
		}})
	}
	if len(j.Txns) == 0 {
		return nil, fmt.Errorf("no transactions found")
	}
	return j, nil
}

func cleanDesc(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// sanitizeAccount turns a category from an export ("Food:Groceries",
// "Salary", "Expenses:Food") into a kasboek account path. A bare
// category gets the root its sign implies: money out is an expense,
// money in is income. Transfers ([Assets:Cash] in QIF) keep their path.
func sanitizeAccount(cat string, cents int64) string {
	cat = strings.TrimSpace(strings.Trim(cat, "[]"))
	cat = strings.ReplaceAll(cat, "/", ":")
	parts := strings.Split(cat, ":")
	for i, p := range parts {
		p = strings.Join(strings.Fields(p), "-")
		parts[i] = p
	}
	path := strings.Join(parts, ":")
	if _, ok := inferType(path); ok {
		return path
	}
	if cents >= 0 {
		return "Income:" + path
	}
	return "Expenses:" + path
}

// parseDecimalCents parses bank amounts exactly: "42.17", "42,17",
// "1.234,56", "1,234.56", "1 234,56", "(42.17)", "42.17-", "€ 42,17".
// More than 2 significant decimals is an error, never a rounding.
// A lone separator with exactly 3 digits after it is read as a
// thousands group (1.234 / 1,234) — bank CSVs format to 2 decimals,
// so that is the safer reading there. Formats whose decimal
// separator is fixed by spec (OFX/CAMT/JSON '.', MT940 ',') pass it
// to parseDecimalCentsSep so 42.170 stays 42.17.
func parseDecimalCents(s string) (int64, error) { return parseDecimalCentsSep(s, 0) }

func parseDecimalCentsSep(s string, forceSep byte) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty amount")
	}
	neg := false
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		neg, s = true, strings.TrimSpace(s[1:len(s)-1])
	}
	if strings.HasSuffix(s, "-") {
		neg, s = true, strings.TrimSpace(strings.TrimSuffix(s, "-"))
	}
	if strings.HasPrefix(s, "-") {
		neg, s = true, strings.TrimSpace(s[1:])
	}
	s = strings.TrimPrefix(s, "+")
	// Strip currency symbols/codes and thousand spaces.
	s = strings.Map(func(r rune) rune {
		if unicode.IsDigit(r) || r == '.' || r == ',' {
			return r
		}
		return -1
	}, s)
	if s == "" {
		return 0, fmt.Errorf("bad amount")
	}
	// Decide the decimal separator: the last of '.'/',' when both are
	// present; a lone separator followed by 1-2 digits (or 3+ with a
	// trailing zero pattern handled below) is decimal, followed by
	// exactly 3 digits in groups is thousands.
	lastDot, lastComma := strings.LastIndex(s, "."), strings.LastIndex(s, ",")
	dec := -1
	switch {
	case forceSep == '.' && lastDot >= 0:
		dec = lastDot
	case forceSep == ',' && lastComma >= 0:
		dec = lastComma
	case lastDot >= 0 && lastComma >= 0:
		dec = max(lastDot, lastComma)
	case lastDot >= 0:
		if len(s)-lastDot-1 != 3 || strings.Count(s, ".") > 1 && len(s)-lastDot-1 == 3 && lastDot > 3 {
			dec = lastDot
		}
		if strings.Count(s, ".") == 1 && len(s)-lastDot-1 == 3 {
			dec = -1 // 1.234 = one thousand two hundred thirty-four
		} else if strings.Count(s, ".") > 1 {
			dec = lastDot
		}
	case lastComma >= 0:
		if strings.Count(s, ",") == 1 && len(s)-lastComma-1 == 3 && lastComma <= 3 {
			dec = -1 // 1,234 thousands (US)
		} else {
			dec = lastComma
		}
	}
	whole, frac := s, ""
	if dec >= 0 {
		whole, frac = s[:dec], s[dec+1:]
	}
	whole = strings.NewReplacer(".", "", ",", "").Replace(whole)
	if whole == "" {
		whole = "0"
	}
	frac = strings.TrimRight(frac, "0")
	if len(frac) > 2 {
		return 0, fmt.Errorf("amount %q has more than 2 decimals", s)
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("bad amount %q", s)
	}
	var f int64
	if frac != "" {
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

var dateLayouts = []string{
	"2006-01-02", "2006/01/02", "20060102",
	"02/01/2006", "02-01-2006", "02.01.2006", // European day-first
	"02/01/06", "02-01-06",
	"2006-01-02T15:04:05", time.RFC3339,
}

func parseImportDate(s, layout string) (string, error) {
	s = strings.TrimSpace(s)
	layouts := dateLayouts
	if layout != "" {
		layouts = []string{layout}
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			return t.Format("2006-01-02"), nil
		}
	}
	// OFX timestamps: 20261216120000.000[-5:EST]
	if len(s) >= 8 {
		if t, err := time.Parse("20060102", s[:8]); err == nil && allDigits(s[:8]) {
			return t.Format("2006-01-02"), nil
		}
	}
	return "", fmt.Errorf("bad date %q", s)
}

func allDigits(s string) bool {
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return s != ""
}

// --- CSV ---

var headerAliases = map[string][]string{
	"date":        {"date", "data", "datum", "booking date", "value date", "transaction date", "posted", "fecha", "date operation", "date de valeur"},
	"description": {"description", "descricao", "descrição", "omschrijving", "payee", "name", "memo", "details", "narrative", "concepto", "libelle", "libellé", "transaction", "merchant"},
	"amount":      {"amount", "montante", "bedrag", "value", "importe", "montant", "transaction amount"},
	"debit":       {"debit", "debito", "débito", "af", "withdrawal", "money out", "paid out", "debit amount"},
	"credit":      {"credit", "credito", "crédito", "bij", "deposit", "money in", "paid in", "credit amount"},
	"account":     {"account", "category", "categoria", "counterpart", "contraparte", "tegenrekening"},
	"currency":    {"currency", "moeda", "valuta", "devise", "moneda"},
	"reference":   {"reference", "referencia", "referência", "ref", "id", "transaction id", "fitid"},
}

func importCSV(data []byte, o *ImportOptions) (*Journal, error) {
	text := strings.TrimPrefix(string(data), "\ufeff")
	m := o.Mapping
	if m == nil {
		m = &ImportMapping{}
	}
	delim := rune(0)
	if m.Delimiter != "" {
		r := []rune(strings.ReplaceAll(m.Delimiter, `\t`, "\t"))
		delim = r[0]
	} else {
		delim = sniffDelimiter(text)
	}
	r := csv.NewReader(strings.NewReader(text))
	r.Comma = delim
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	r.LazyQuotes = true
	rows, err := r.ReadAll()
	if err != nil {
		return nil, err
	}
	if m.SkipRows > 0 {
		if m.SkipRows >= len(rows) {
			return nil, fmt.Errorf("skip_rows %d past end of file", m.SkipRows)
		}
		rows = rows[m.SkipRows:]
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("empty file")
	}
	cols := map[string]int{}
	dataRows := rows
	if m.NoHeader {
		for field, spec := range map[string]string{
			"date": m.Date, "description": m.Description, "amount": m.Amount,
			"debit": m.Debit, "credit": m.Credit, "account": m.Account,
			"currency": m.Currency, "reference": m.Reference,
		} {
			if spec != "" {
				n, err := strconv.Atoi(spec)
				if err != nil || n < 1 {
					return nil, fmt.Errorf("mapping %s: %q is not a column number (no_header)", field, spec)
				}
				cols[field] = n - 1
			}
		}
	} else {
		header := rows[0]
		dataRows = rows[1:]
		// Explicit mapping wins; aliases fill the rest.
		specs := map[string]string{
			"date": m.Date, "description": m.Description, "amount": m.Amount,
			"debit": m.Debit, "credit": m.Credit, "account": m.Account,
			"currency": m.Currency, "reference": m.Reference,
		}
		for field, spec := range specs {
			if spec == "" {
				continue
			}
			if n, err := strconv.Atoi(spec); err == nil {
				cols[field] = n - 1
				continue
			}
			for i, h := range header {
				if strings.EqualFold(strings.TrimSpace(h), spec) {
					cols[field] = i
				}
			}
			if _, ok := cols[field]; !ok {
				return nil, fmt.Errorf("mapping %s: column %q not in header %v", field, spec, header)
			}
		}
		for field, aliases := range headerAliases {
			if _, ok := cols[field]; ok {
				continue
			}
			for i, h := range header {
				h = strings.ToLower(strings.TrimSpace(h))
				for _, a := range aliases {
					if h == a {
						cols[field] = i
					}
				}
			}
		}
	}
	if _, ok := cols["date"]; !ok {
		return nil, fmt.Errorf("no date column found (use --map to name the columns)")
	}
	if _, ok := cols["amount"]; !ok {
		if _, d := cols["debit"]; !d {
			if _, c := cols["credit"]; !c {
				return nil, fmt.Errorf("no amount or debit/credit column found (use --map)")
			}
		}
	}
	get := func(row []string, field string) string {
		if i, ok := cols[field]; ok && i < len(row) {
			return strings.TrimSpace(row[i])
		}
		return ""
	}
	var entries []bankEntry
	for n, row := range dataRows {
		if len(row) == 0 || strings.Join(row, "") == "" {
			continue
		}
		date, err := parseImportDate(get(row, "date"), m.DateFormat)
		if err != nil {
			return nil, fmt.Errorf("row %d: %w", n+2, err)
		}
		var cents int64
		if a := get(row, "amount"); a != "" {
			if cents, err = parseDecimalCents(a); err != nil {
				return nil, fmt.Errorf("row %d: %w", n+2, err)
			}
		} else {
			// Debit column = money out, credit = money in; banks
			// print them unsigned (or occasionally signed).
			if d := get(row, "debit"); d != "" {
				v, err := parseDecimalCents(d)
				if err != nil {
					return nil, fmt.Errorf("row %d: %w", n+2, err)
				}
				cents -= abs64(v)
			}
			if c := get(row, "credit"); c != "" {
				v, err := parseDecimalCents(c)
				if err != nil {
					return nil, fmt.Errorf("row %d: %w", n+2, err)
				}
				cents += abs64(v)
			}
		}
		desc := get(row, "description")
		entries = append(entries, bankEntry{
			Date: date, Desc: desc, Cents: cents,
			Currency:  strings.ToUpper(get(row, "currency")),
			Reference: get(row, "reference"), Category: get(row, "account"),
		})
	}
	return entriesToJournal(entries, o)
}

func sniffDelimiter(text string) rune {
	first, _, _ := strings.Cut(text, "\n")
	best, bestN := ',', -1
	for _, d := range []rune{';', '\t', '|', ','} {
		if n := strings.Count(first, string(d)); n > bestN {
			best, bestN = d, n
		}
	}
	return best
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// --- OFX / QFX ---

var ofxTag = regexp.MustCompile(`(?s)<(DTPOSTED|TRNAMT|NAME|MEMO|FITID|CURDEF|TRNTYPE)>([^<\r\n]*)`)

func importOFX(data []byte, o *ImportOptions) (*Journal, error) {
	s := string(data)
	currency := o.Currency
	if m := regexp.MustCompile(`<CURDEF>([A-Za-z]{3})`).FindStringSubmatch(s); m != nil {
		currency = strings.ToUpper(m[1])
	}
	var entries []bankEntry
	// Split on transaction blocks; OFX 1.x is SGML-ish (unclosed tags),
	// 2.x is XML — the tag regex handles both.
	blocks := regexp.MustCompile(`(?i)<STMTTRN>`).Split(s, -1)
	for _, b := range blocks[1:] {
		if i := strings.Index(strings.ToUpper(b), "</STMTTRN>"); i >= 0 {
			b = b[:i]
		}
		f := map[string]string{}
		for _, m := range ofxTag.FindAllStringSubmatch(b, -1) {
			f[strings.ToUpper(m[1])] = strings.TrimSpace(m[2])
		}
		if f["DTPOSTED"] == "" || f["TRNAMT"] == "" {
			continue
		}
		date, err := parseImportDate(f["DTPOSTED"], "")
		if err != nil {
			return nil, err
		}
		cents, err := parseDecimalCentsSep(f["TRNAMT"], '.')
		if err != nil {
			return nil, err
		}
		desc := f["NAME"]
		if f["MEMO"] != "" && !strings.EqualFold(f["MEMO"], desc) {
			if desc != "" {
				desc += " — "
			}
			desc += f["MEMO"]
		}
		entries = append(entries, bankEntry{
			Date: date, Desc: desc, Cents: cents, Currency: currency,
			Reference: f["FITID"],
		})
	}
	return entriesToJournal(entries, o)
}

// --- QIF ---

func importQIF(data []byte, o *ImportOptions) (*Journal, error) {
	var entries []bankEntry
	var cur *bankEntry
	flush := func() {
		if cur != nil && cur.Date != "" {
			entries = append(entries, *cur)
		}
		cur = nil
	}
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimRight(raw, "\r")
		if line == "" {
			continue
		}
		if line == "^" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "!") {
			continue
		}
		if cur == nil {
			cur = &bankEntry{Currency: o.Currency}
		}
		code, val := line[0], strings.TrimSpace(line[1:])
		switch code {
		case 'D':
			// QIF dates: MM/DD/YYYY (US) or DD/MM/YYYY; an apostrophe
			// year (12/16'26) is also seen. Try day-first only when
			// the first field cannot be a month.
			d, err := parseQIFDate(val)
			if err != nil {
				return nil, err
			}
			cur.Date = d
		case 'T', 'U':
			c, err := parseDecimalCentsSep(val, '.')
			if err != nil {
				return nil, err
			}
			cur.Cents = c
		case 'P':
			cur.Desc = val
		case 'M':
			if cur.Desc == "" {
				cur.Desc = val
			} else if !strings.Contains(cur.Desc, val) {
				cur.Desc += " — " + val
			}
		case 'L':
			cur.Category = val
		case 'N':
			cur.Reference = val
		}
	}
	flush()
	return entriesToJournal(entries, o)
}

func parseQIFDate(s string) (string, error) {
	s = strings.ReplaceAll(s, "'", "/20")
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == '-' || r == '.' })
	if len(parts) != 3 {
		return parseImportDate(s, "")
	}
	a, _ := strconv.Atoi(parts[0])
	layouts := []string{"01/02/2006", "01/02/06"} // US month-first (QIF default)
	if a > 12 {
		layouts = []string{"02/01/2006", "02/01/06"}
	}
	sep := "/"
	if strings.Contains(s, "-") {
		sep = "-"
	} else if strings.Contains(s, ".") {
		sep = "."
	}
	for _, l := range layouts {
		if t, err := time.Parse(strings.ReplaceAll(l, "/", sep), s); err == nil {
			return t.Format("2006-01-02"), nil
		}
	}
	return "", fmt.Errorf("bad QIF date %q", s)
}

// --- MT940 ---

var mt940Line = regexp.MustCompile(`(?m)^:61:(\d{6})(\d{4})?(RC|RD|CR|DR|C|D)([A-Z])?([\d,]+)`)

func importMT940(data []byte, o *ImportOptions) (*Journal, error) {
	s := strings.ReplaceAll(string(data), "\r\n", "\n")
	currency := o.Currency
	if m := regexp.MustCompile(`(?m)^:60[FM]:[CD]\d{6}([A-Z]{3})`).FindStringSubmatch(s); m != nil {
		currency = m[1]
	}
	locs := mt940Line.FindAllStringSubmatchIndex(s, -1)
	if len(locs) == 0 {
		return nil, fmt.Errorf("no :61: transaction lines found")
	}
	var entries []bankEntry
	for i, loc := range locs {
		m := mt940Line.FindStringSubmatch(s[loc[0]:loc[1]])
		date, err := time.Parse("060102", m[1])
		if err != nil {
			return nil, err
		}
		cents, err := parseDecimalCentsSep(m[5], ',')
		if err != nil {
			return nil, err
		}
		// C/CR = credit (money in), D/DR = debit (money out);
		// RC/RD are reversals and flip the sign.
		switch m[3] {
		case "D", "DR", "RC":
			cents = -abs64(cents)
		default:
			cents = abs64(cents)
		}
		end := len(s)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		chunk := s[loc[1]:end]
		desc := ""
		if j := strings.Index(chunk, ":86:"); j >= 0 {
			rest := chunk[j+4:]
			if k := regexp.MustCompile(`(?m)^:\d\d[A-Z]?:`).FindStringIndex(rest); k != nil {
				rest = rest[:k[0]]
			}
			desc = cleanMT940Desc(rest)
		}
		entries = append(entries, bankEntry{
			Date: date.Format("2006-01-02"), Desc: desc, Cents: cents, Currency: currency,
		})
	}
	return entriesToJournal(entries, o)
}

func cleanMT940Desc(s string) string {
	// Structured :86: fields look like ?20text?21more?32name.
	s = regexp.MustCompile(`\?\d\d`).ReplaceAllString(s, " ")
	return cleanDesc(s)
}

// --- CAMT.053 ---

func importCAMT(data []byte, o *ImportOptions) (*Journal, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var entries []bankEntry
	var cur *bankEntry
	var path []string
	var text strings.Builder
	currency := o.Currency
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			path = append(path, t.Name.Local)
			text.Reset()
			if t.Name.Local == "Ntry" {
				cur = &bankEntry{Currency: currency}
			}
			if cur != nil && t.Name.Local == "Amt" {
				for _, a := range t.Attr {
					if a.Name.Local == "Ccy" {
						cur.Currency = a.Value
					}
				}
			}
			if t.Name.Local == "Ccy" && cur == nil {
				// statement currency, read on EndElement below
			}
		case xml.CharData:
			text.Write(t)
		case xml.EndElement:
			val := strings.TrimSpace(text.String())
			in := func(names ...string) bool {
				for _, p := range path {
					for _, n := range names {
						if p == n {
							return true
						}
					}
				}
				return false
			}
			switch t.Name.Local {
			case "Ccy":
				if cur == nil && len(val) == 3 {
					currency = val
				}
			case "Amt":
				if cur != nil && in("Ntry") && !in("TxDtls") {
					c, err := parseDecimalCentsSep(val, '.')
					if err != nil {
						return nil, err
					}
					cur.Cents = abs64(c)
					if cur.debit {
						cur.Cents = -cur.Cents
					}
				}
			case "CdtDbtInd":
				if cur != nil && !in("TxDtls") {
					if val == "DBIT" {
						cur.debit = true
						cur.Cents = -abs64(cur.Cents)
					} else {
						cur.Cents = abs64(cur.Cents)
					}
				}
			case "Dt", "DtTm":
				if cur != nil && cur.Date == "" && (in("BookgDt") || in("ValDt")) {
					d, err := parseImportDate(val, "")
					if err != nil {
						return nil, err
					}
					cur.Date = d
				}
			case "Ustrd", "AddtlNtryInf", "AddtlTxInf":
				if cur != nil && val != "" && !strings.Contains(cur.Desc, val) {
					if cur.Desc != "" {
						cur.Desc += " — "
					}
					cur.Desc += val
				}
			case "Nm":
				if cur != nil && (in("Cdtr") || in("Dbtr")) && val != "" && !strings.Contains(cur.Desc, val) {
					if cur.Desc != "" {
						cur.Desc = val + " — " + cur.Desc
					} else {
						cur.Desc = val
					}
				}
			case "AcctSvcrRef", "EndToEndId":
				if cur != nil && val != "" && val != "NOTPROVIDED" {
					cur.Reference = val
				}
			case "Ntry":
				if cur != nil && cur.Date != "" {
					entries = append(entries, *cur)
				}
				cur = nil
			}
			if len(path) > 0 {
				path = path[:len(path)-1]
			}
			text.Reset()
		}
	}
	return entriesToJournal(entries, o)
}

// --- JSON ---

type jsonSplit struct {
	Account  string          `json:"account"`
	Amount   json.RawMessage `json:"amount"`
	Cents    *int64          `json:"cents"`
	Currency string          `json:"currency"`
	Memo     string          `json:"memo"`
}

type jsonTxn struct {
	Date        string          `json:"date"`
	Description string          `json:"description"`
	Desc        string          `json:"desc"`
	Payee       string          `json:"payee"`
	Amount      json.RawMessage `json:"amount"`
	Cents       *int64          `json:"cents"`
	Account     string          `json:"account"`
	Counterpart string          `json:"counterpart"`
	Category    string          `json:"category"`
	Currency    string          `json:"currency"`
	Reference   string          `json:"reference"`
	Splits      []jsonSplit     `json:"splits"`
}

func jsonAmount(raw json.RawMessage, cents *int64) (int64, error) {
	if cents != nil {
		return *cents, nil
	}
	if len(raw) == 0 {
		return 0, fmt.Errorf("missing amount")
	}
	s := strings.Trim(string(raw), `"`)
	return parseDecimalCentsSep(s, '.')
}

func importJSON(data []byte, o *ImportOptions) (*Journal, error) {
	var list []jsonTxn
	var wrapped struct {
		Transactions []jsonTxn `json:"transactions"`
	}
	if err := json.Unmarshal(data, &wrapped); err == nil && wrapped.Transactions != nil {
		list = wrapped.Transactions
	} else if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	j := &Journal{}
	seen := map[string]bool{}
	addAccount := func(path, currency string) error {
		if seen[path] {
			return nil
		}
		t, ok := inferType(path)
		if !ok {
			return fmt.Errorf("cannot infer type of account %q", path)
		}
		seen[path] = true
		j.Accounts = append(j.Accounts, Account{Path: path, Type: t, Currency: currency})
		return nil
	}
	var entries []bankEntry
	for i, t := range list {
		date, err := parseImportDate(t.Date, "")
		if err != nil {
			return nil, fmt.Errorf("transaction %d: %w", i+1, err)
		}
		desc := t.Description
		if desc == "" {
			desc = t.Desc
		}
		if desc == "" {
			desc = t.Payee
		}
		cur := strings.ToUpper(t.Currency)
		if cur == "" {
			cur = o.Currency
		}
		if len(t.Splits) > 0 {
			txn := Txn{Date: date, Desc: cleanDesc(desc)}
			for _, sp := range t.Splits {
				c, err := jsonAmount(sp.Amount, sp.Cents)
				if err != nil {
					return nil, fmt.Errorf("transaction %d: %w", i+1, err)
				}
				sc := strings.ToUpper(sp.Currency)
				if sc == "" {
					sc = cur
				}
				if err := addAccount(sp.Account, sc); err != nil {
					return nil, err
				}
				txn.Splits = append(txn.Splits, Split{Account: sp.Account, Cents: c, Currency: sc, Memo: sp.Memo})
			}
			j.Txns = append(j.Txns, txn)
			continue
		}
		c, err := jsonAmount(t.Amount, t.Cents)
		if err != nil {
			return nil, fmt.Errorf("transaction %d: %w", i+1, err)
		}
		cat := t.Counterpart
		if cat == "" {
			cat = t.Category
		}
		entries = append(entries, bankEntry{
			Date: date, Desc: desc, Cents: c, Currency: cur,
			Reference: t.Reference, Category: cat, Account: t.Account,
		})
	}
	if len(entries) > 0 {
		ej, err := entriesToJournal(entries, o)
		if err != nil {
			return nil, err
		}
		for _, a := range ej.Accounts {
			if err := addAccount(a.Path, a.Currency); err != nil {
				return nil, err
			}
		}
		j.Txns = append(j.Txns, ej.Txns...)
	}
	if len(j.Txns) == 0 {
		return nil, fmt.Errorf("no transactions found")
	}
	return j, nil
}

// MergeJournals unions two journals, deduping transactions by
// content-hash ID — importing an overlapping statement into an
// existing book adds only the new transactions.
func MergeJournals(a, b *Journal) *Journal {
	out := &Journal{}
	seenAcct := map[string]bool{}
	for _, j := range []*Journal{a, b} {
		for _, acct := range j.Accounts {
			if !seenAcct[acct.Path] {
				seenAcct[acct.Path] = true
				out.Accounts = append(out.Accounts, acct)
			}
		}
	}
	seenTxn := map[string]bool{}
	for _, j := range []*Journal{a, b} {
		for _, t := range j.Txns {
			if !seenTxn[t.ID()] {
				seenTxn[t.ID()] = true
				out.Txns = append(out.Txns, t)
			}
		}
	}
	return out
}

// ImportText converts an export to canonical journal text, optionally
// merged into an existing journal (dedupe by content hash). This is
// the GUI/WASM entry point; the CLI uses ParseImport directly.
func ImportText(name, text, existing string, opts ImportOptions) (string, error) {
	j, err := ParseImport(name, []byte(text), opts)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(existing) != "" {
		cur, err := ParseJournal(existing)
		if err != nil {
			return "", err
		}
		j = MergeJournals(cur, j)
	}
	return j.Render(), nil
}
