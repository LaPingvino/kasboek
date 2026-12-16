package kasboek

import (
	"strings"
	"testing"
)

func TestParseDecimalCentsBankFormats(t *testing.T) {
	for in, want := range map[string]int64{
		"42.17": 4217, "42,17": 4217, "1.234,56": 123456,
		"1,234.56": 123456, "1 234,56": 123456, "(42.17)": -4217,
		"42.17-": -4217, "€ 42,17": 4217, "-0,05": -5,
		"1.234": 123400, "1,234": 123400,
		"2000": 200000, "0,5": 50,
	} {
		got, err := parseDecimalCents(in)
		if err != nil || got != want {
			t.Errorf("parseDecimalCents(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	if _, err := parseDecimalCentsSep("10.505", '.'); err == nil {
		t.Error("sub-cent amount accepted (would need rounding)")
	}
	if got, err := parseDecimalCentsSep("42.170", '.'); err != nil || got != 4217 {
		t.Errorf("OFX-style 42.170 = %d, %v; want 4217", got, err)
	}
}

func TestImportCSVEuropean(t *testing.T) {
	csv := "Data;Descrição;Montante\n" +
		"02/12/2026;Supermercado;-42,17\n" +
		"03/12/2026;Salário;2.000,00\n"
	j, err := ParseImport("extrato.csv", []byte(csv), ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(j.Txns) != 2 {
		t.Fatalf("txns = %d", len(j.Txns))
	}
	if got := j.Balances()["Assets:Bank:Checking"]; got != 195783 {
		t.Errorf("checking = %d, want 195783", got)
	}
	if got := j.Balances()["Expenses:Uncategorized"]; got != 4217 {
		t.Errorf("expenses = %d", got)
	}
	if got := j.Balances()["Income:Uncategorized"]; got != -200000 {
		t.Errorf("income = %d", got)
	}
	// Round-trips through the journal format.
	if _, err := ParseJournal(j.Render()); err != nil {
		t.Errorf("rendered import does not parse: %v", err)
	}
}

func TestImportCSVDebitCreditAndRules(t *testing.T) {
	csv := "Date,Description,Debit,Credit\n" +
		"2026-12-02,COFFEE SHOP,3.50,\n" +
		"2026-12-03,Employer BV,,2000.00\n"
	j, err := ParseImport("bank.csv", []byte(csv), ImportOptions{
		Rules: []ImportRule{{Match: "coffee", Account: "Expenses:Food:Coffee"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := j.Balances()["Expenses:Food:Coffee"]; got != 350 {
		t.Errorf("coffee = %d, want 350 (rule not applied)", got)
	}
	if got := j.Balances()["Assets:Bank:Checking"]; got != 199650 {
		t.Errorf("checking = %d", got)
	}
}

func TestImportCSVMapping(t *testing.T) {
	csv := "junk line from the bank\nwhen;what;how much\n2026-12-02;Train;49,00\n"
	m := &ImportMapping{Date: "when", Description: "what", Amount: "how much", SkipRows: 1}
	j, err := ParseImport("x.csv", []byte(csv), ImportOptions{Mapping: m, Counterpart: "Expenses:Transport"})
	if err != nil {
		t.Fatal(err)
	}
	// Positive amount = money in, counterpart forced by option.
	if got := j.Balances()["Expenses:Transport"]; got != -4900 {
		t.Errorf("transport = %d", got)
	}
}

func TestImportOFX(t *testing.T) {
	ofx := "OFXHEADER:100\n<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>EUR\n" +
		"<BANKTRANLIST>\n" +
		"<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20261202<TRNAMT>-42.17<FITID>abc123<NAME>Supermarket</STMTTRN>\n" +
		"<STMTTRN><TRNTYPE>CREDIT<DTPOSTED>20261203120000<TRNAMT>2000.00<FITID>def456<NAME>Employer</STMTTRN>\n" +
		"</BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"
	j, err := ParseImport("statement.ofx", []byte(ofx), ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(j.Txns) != 2 || j.Balances()["Assets:Bank:Checking"] != 195783 {
		t.Fatalf("txns=%d bal=%d", len(j.Txns), j.Balances()["Assets:Bank:Checking"])
	}
	if !strings.Contains(j.Render(), "ref:abc123") {
		t.Error("FITID not kept as reference (dedupe would be weaker)")
	}
}

func TestImportQIF(t *testing.T) {
	qif := "!Type:Bank\n" +
		"D12/02/2026\nT-42.17\nPSupermarket\nLFood:Groceries\n^\n" +
		"D12/03/2026\nT2000.00\nPEmployer\nLSalary\n^\n"
	j, err := ParseImport("bank.qif", []byte(qif), ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := j.Balances()["Expenses:Food:Groceries"]; got != 4217 {
		t.Errorf("groceries = %d (category root not inferred)", got)
	}
	if got := j.Balances()["Income:Salary"]; got != -200000 {
		t.Errorf("salary = %d", got)
	}
}

func TestImportMT940(t *testing.T) {
	mt := ":20:STARTUMS\n:25:NL00BANK0123456789\n:60F:C261201EUR1000,00\n" +
		":61:2612021202D42,17NTRFNONREF\n:86:?20Supermarket?32Market BV\n" +
		":61:2612031203C2000,00NTRFNONREF\n:86:Salary December\n" +
		":62F:C261203EUR2957,83\n"
	j, err := ParseImport("statement.sta", []byte(mt), ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(j.Txns) != 2 || j.Balances()["Assets:Bank:Checking"] != 195783 {
		t.Fatalf("txns=%d bal=%d", len(j.Txns), j.Balances()["Assets:Bank:Checking"])
	}
	if !strings.Contains(j.Txns[0].Desc, "Supermarket") {
		t.Errorf("desc = %q", j.Txns[0].Desc)
	}
}

func TestImportCAMT(t *testing.T) {
	camt := `<?xml version="1.0"?><Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.02">` +
		`<BkToCstmrStmt><Stmt><Acct><Ccy>EUR</Ccy></Acct>` +
		`<Ntry><Amt Ccy="EUR">42.17</Amt><CdtDbtInd>DBIT</CdtDbtInd>` +
		`<BookgDt><Dt>2026-12-02</Dt></BookgDt><AcctSvcrRef>REF1</AcctSvcrRef>` +
		`<NtryDtls><TxDtls><RmtInf><Ustrd>Supermarket</Ustrd></RmtInf></TxDtls></NtryDtls></Ntry>` +
		`<Ntry><Amt Ccy="EUR">2000.00</Amt><CdtDbtInd>CRDT</CdtDbtInd>` +
		`<BookgDt><Dt>2026-12-03</Dt></BookgDt>` +
		`<NtryDtls><TxDtls><RltdPties><Dbtr><Nm>Employer BV</Nm></Dbtr></RltdPties>` +
		`<RmtInf><Ustrd>Salary</Ustrd></RmtInf></TxDtls></NtryDtls></Ntry>` +
		`</Stmt></BkToCstmrStmt></Document>`
	j, err := ParseImport("statement.xml", []byte(camt), ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(j.Txns) != 2 || j.Balances()["Assets:Bank:Checking"] != 195783 {
		t.Fatalf("txns=%d bal=%d", len(j.Txns), j.Balances()["Assets:Bank:Checking"])
	}
}

func TestImportJSON(t *testing.T) {
	js := `[{"date":"2026-12-02","description":"Groceries","amount":"-42.17","category":"Expenses:Food"},
	{"date":"2026-12-03","description":"Salary","splits":[
	  {"account":"Assets:Bank:Checking","amount":2000},
	  {"account":"Income:Salary","amount":-2000}]}]`
	j, err := ParseImport("export.json", []byte(js), ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if j.Balances()["Assets:Bank:Checking"] != 195783 {
		t.Errorf("checking = %d", j.Balances()["Assets:Bank:Checking"])
	}
}

func TestImportAutoDetectAndReimportStable(t *testing.T) {
	csv := "Date,Description,Amount\n2026-12-02,Coffee,-3.50\n"
	a, err := ParseImport("download", []byte(csv), ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := ParseImport("download", []byte(csv), ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if a.Txns[0].ID() != b.Txns[0].ID() {
		t.Error("same export imported twice gives different IDs: re-import would double")
	}
	if got := DetectImportFormat("x.qfx", nil); got != "ofx" {
		t.Errorf("qfx detected as %s", got)
	}
}

func TestMergeJournalsDedupesOverlap(t *testing.T) {
	a, _ := ParseImport("a.csv", []byte("Date,Description,Amount\n2026-12-02,Coffee,-3.50\n2026-12-03,Salary,2000.00\n"), ImportOptions{})
	b, _ := ParseImport("b.csv", []byte("Date,Description,Amount\n2026-12-03,Salary,2000.00\n2026-12-04,Rent,-650.00\n"), ImportOptions{})
	m := MergeJournals(a, b)
	if len(m.Txns) != 3 {
		t.Errorf("merged txns = %d, want 3 (overlap deduped)", len(m.Txns))
	}
	out, err := ImportText("b.csv", "Date,Description,Amount\n2026-12-04,Rent,-650.00\n", a.Render(), ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	j, err := ParseJournal(out)
	if err != nil || len(j.Txns) != 3 {
		t.Errorf("ImportText merge: %v txns=%d", err, len(j.Txns))
	}
}
