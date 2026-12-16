// kasboek CLI: one exact core (package kasboek), several frontends —
// this CLI, the TUI (tui.go), the GUI (gui.go, also WASM on Pages),
// reports through InQuire (inquire.go). Accolade-style: the model is
// the product; every face renders the same validated journal.
package main

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"kasboek"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "kasboek:", err)
		os.Exit(1)
	}
}

func usage() error {
	return fmt.Errorf(`usage:
  kasboek init <dir>              create a Dolt book
  kasboek check <journal>         parse + validate only
  kasboek add <journal> <date> <amount> <debit-acct> <credit-acct> <description...>
  kasboek convert <file|-> [import flags] [-o out.journal] [--into book.journal]
                                  (--into merges, deduping overlap)
                                  bank export -> journal text (preview/edit, then import)
  kasboek import <dir> <file|-> [import flags]
                                  idempotent, one Dolt commit; any importable format
  import flags: --format auto|journal|csv|ofx|qif|mt940|camt|json
                --account Assets:Bank:Checking   (the statement's account)
                --counterpart Expenses:Food     (default: by sign, Uncategorized)
                --currency EUR  --map mapping.json  --rule coffee=Expenses:Food:Coffee
  kasboek balance <dir|journal>
  kasboek register <dir|journal> <account-prefix>
  kasboek report <dir|journal>    balance sheet + income statement
  kasboek document <dir|journal> [-o report.dj|report.pdf|report.docx|...]
                                  InQuire .dj; with -o non-.dj, inquire checks + renders
  kasboek export <dir|journal> [--format journal|json|csv]
  kasboek tui <dir|journal>       terminal UI (1-4 views, j/k, enter, q)
  kasboek gui <dir|journal> [addr]  web GUI on localhost (default 127.0.0.1:8765)
  kasboek sample                  print the generic sample journal`)
}

func run(args []string) error {
	if len(args) == 0 {
		return usage()
	}
	switch args[0] {
	case "sample":
		fmt.Print(kasboek.SampleJournal)
		return nil
	case "init":
		if len(args) != 2 {
			return usage()
		}
		return cmdInit(args[1])
	case "check":
		if len(args) != 2 {
			return usage()
		}
		j, err := loadSource(args[1])
		if err != nil {
			return err
		}
		fmt.Printf("ok: %d accounts, %d transactions, all balanced\n", len(j.Accounts), len(j.Txns))
		return nil
	case "add":
		if len(args) < 7 {
			return usage()
		}
		return cmdAdd(args[1], args[2], args[3], args[4], args[5], strings.Join(args[6:], " "))
	case "convert":
		pos, opts, out, into, err := parseImportArgs(args[1:])
		if err != nil || len(pos) != 1 {
			if err != nil {
				return err
			}
			return usage()
		}
		j, err := readImport(pos[0], opts)
		if err != nil {
			return err
		}
		if into != "" {
			cur, err := loadSource(into)
			if err != nil {
				return err
			}
			j = kasboek.MergeJournals(cur, j)
		}
		if out == "" {
			fmt.Print(j.Render())
		} else if err := os.WriteFile(out, []byte(j.Render()), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "converted %d transactions, %d accounts\n", len(j.Txns), len(j.Accounts))
		return nil
	case "import":
		pos, opts, _, _, err := parseImportArgs(args[1:])
		if err != nil || len(pos) != 2 {
			if err != nil {
				return err
			}
			return usage()
		}
		return cmdImport(pos[0], pos[1], opts)
	case "balance", "report":
		if len(args) != 2 {
			return usage()
		}
		j, err := loadSource(args[1])
		if err != nil {
			return err
		}
		if args[0] == "balance" {
			printBalances(j)
		} else {
			printReport(j)
		}
		return nil
	case "export":
		format := "journal"
		pos := args[1:]
		if len(pos) == 3 && pos[1] == "--format" {
			format, pos = pos[2], pos[:1]
		}
		if len(pos) != 1 {
			return usage()
		}
		j, err := loadSource(pos[0])
		if err != nil {
			return err
		}
		return printExport(j, format)
	case "register":
		if len(args) != 3 {
			return usage()
		}
		j, err := loadSource(args[1])
		if err != nil {
			return err
		}
		printRegister(j, args[2])
		return nil
	case "document":
		if len(args) != 2 && len(args) != 4 {
			return usage()
		}
		j, err := loadSource(args[1])
		if err != nil {
			return err
		}
		if len(args) == 2 {
			fmt.Print(j.RenderDocument())
			return nil
		}
		if args[2] != "-o" {
			return usage()
		}
		return writeDocument(j, args[3])
	case "tui":
		if len(args) != 2 {
			return usage()
		}
		j, err := loadSource(args[1])
		if err != nil {
			return err
		}
		return runTUI(j, os.Stdin, os.Stdout)
	case "gui":
		if len(args) < 2 || len(args) > 3 {
			return usage()
		}
		addr := "127.0.0.1:8765"
		if len(args) == 3 {
			addr = args[2]
		}
		return runGUI(args[1], addr)
	}
	return usage()
}

// loadSource: a Dolt book directory, or any importable file
// (.journal, bank CSV/OFX/QIF/MT940/CAMT, JSON; "-" is stdin).
func loadSource(path string) (*kasboek.Journal, error) {
	if path != "-" {
		if fi, err := os.Stat(path); err == nil && fi.IsDir() {
			return load(path)
		}
	}
	return readImport(path, kasboek.ImportOptions{})
}

func readImport(path string, opts kasboek.ImportOptions) (*kasboek.Journal, error) {
	var (
		b    []byte
		err  error
		name = path
	)
	if path == "-" {
		name = "stdin"
		b, err = io.ReadAll(os.Stdin)
	} else {
		b, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, err
	}
	return kasboek.ParseImport(name, b, opts)
}

// parseImportArgs splits positionals from the import flags shared by
// convert and import.
func parseImportArgs(args []string) (pos []string, opts kasboek.ImportOptions, out, into string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", a)
			}
			i++
			return args[i], nil
		}
		var v string
		switch a {
		case "--format", "--account", "--counterpart", "--currency", "--map", "--rule", "-o", "--into":
			if v, err = next(); err != nil {
				return nil, opts, "", "", err
			}
		}
		switch a {
		case "--format":
			opts.Format = v
		case "--account":
			opts.Account = v
		case "--counterpart":
			opts.Counterpart = v
		case "--currency":
			opts.Currency = v
		case "-o":
			out = v
		case "--into":
			into = v
		case "--rule":
			match, acct, ok := strings.Cut(v, "=")
			if !ok || match == "" || acct == "" {
				return nil, opts, "", "", fmt.Errorf("--rule wants pattern=Account:Path, got %q", v)
			}
			opts.Rules = append(opts.Rules, kasboek.ImportRule{Match: match, Account: acct})
		case "--map":
			b, err := os.ReadFile(v)
			if err != nil {
				return nil, opts, "", "", err
			}
			var m kasboek.ImportMapping
			if err := json.Unmarshal(b, &m); err != nil {
				return nil, opts, "", "", fmt.Errorf("%s: %w", v, err)
			}
			opts.Mapping = &m
		default:
			if strings.HasPrefix(a, "-") && a != "-" {
				return nil, opts, "", "", fmt.Errorf("unknown flag %s", a)
			}
			pos = append(pos, a)
		}
	}
	return pos, opts, out, into, nil
}

func printExport(j *kasboek.Journal, format string) error {
	switch format {
	case "journal":
		fmt.Print(j.Render())
	case "json":
		type split struct {
			Account  string `json:"account"`
			Cents    int64  `json:"cents"`
			Currency string `json:"currency"`
			Memo     string `json:"memo,omitempty"`
		}
		type txn struct {
			Date        string  `json:"date"`
			Description string  `json:"description"`
			Splits      []split `json:"splits"`
		}
		var out []txn
		for _, t := range j.Summarize().Register {
			ot := txn{Date: t.Date, Description: t.Desc}
			for _, sp := range t.Splits {
				ot.Splits = append(ot.Splits, split{sp.Account, sp.Cents, sp.Currency, sp.Memo})
			}
			out = append(out, ot)
		}
		b, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(b))
	case "csv":
		w := csv.NewWriter(os.Stdout)
		w.Write([]string{"date", "description", "account", "amount", "currency", "memo"})
		for _, t := range j.Summarize().Register {
			for _, sp := range t.Splits {
				w.Write([]string{t.Date, t.Desc, sp.Account, kasboek.FmtCents(sp.Cents), sp.Currency, sp.Memo})
			}
		}
		w.Flush()
		return w.Error()
	default:
		return fmt.Errorf("unknown export format %q (journal|json|csv)", format)
	}
	return nil
}

func cmdAdd(path, date, amount, debit, credit, desc string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	out, err := kasboek.AppendSimple(string(b), date, desc, debit, credit, amount, "EUR")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
		return err
	}
	fmt.Printf("added %s %s %s (%s <- %s)\n", date, desc, amount, debit, credit)
	return nil
}

// --- Dolt store (via the dolt CLI; no driver dependency) ---

func dolt(dir string, args ...string) (string, error) {
	cmd := exec.Command("dolt", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("dolt %s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func sql(dir, q string) ([][]string, error) {
	out, err := dolt(dir, "sql", "-q", q, "-r", "csv")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(out) == "" {
		return nil, nil
	}
	rows, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	if err != nil {
		return nil, err
	}
	return rows[1:], nil
}

func esc(s string) string { return strings.ReplaceAll(s, "'", "''") }

const schema = `
create table if not exists accounts (
  path varchar(255) primary key, type varchar(16), currency varchar(3));
create table if not exists transactions (
  id varchar(32) primary key, date date, description varchar(1024));
create table if not exists splits (
  txn_id varchar(32), n int, account varchar(255),
  cents bigint, currency varchar(3), memo varchar(1024),
  primary key (txn_id, n));`

func cmdInit(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, ".dolt")); os.IsNotExist(err) {
		if _, err := dolt(dir, "init", "--name", "kasboek", "--email", "kasboek@localhost"); err != nil {
			return err
		}
	}
	if _, err := dolt(dir, "sql", "-q", schema); err != nil {
		return err
	}
	if _, err := dolt(dir, "add", "-A"); err != nil {
		return err
	}
	if _, err := dolt(dir, "commit", "-m", "kasboek: schema"); err != nil {
		if _, e2 := dolt(dir, "status"); e2 != nil {
			return err
		}
	}
	fmt.Println("book ready in", dir)
	return nil
}

func cmdImport(dir, path string, opts kasboek.ImportOptions) error {
	j, err := readImport(path, opts)
	if err != nil {
		return err
	}
	var q strings.Builder
	for _, a := range j.Accounts {
		fmt.Fprintf(&q, "insert ignore into accounts values ('%s','%s','%s');\n",
			esc(a.Path), esc(a.Type), esc(a.Currency))
	}
	newTxns := 0
	for _, t := range j.Txns {
		rows, err := sql(dir, fmt.Sprintf("select count(*) from transactions where id='%s'", t.ID()))
		if err != nil {
			return err
		}
		if len(rows) > 0 && rows[0][0] != "0" {
			continue
		}
		newTxns++
		fmt.Fprintf(&q, "insert into transactions values ('%s','%s','%s');\n", t.ID(), t.Date, esc(t.Desc))
		for i, s := range t.Splits {
			fmt.Fprintf(&q, "insert into splits values ('%s',%d,'%s',%d,'%s','%s');\n",
				t.ID(), i, esc(s.Account), s.Cents, esc(s.Currency), esc(s.Memo))
		}
	}
	if q.Len() > 0 {
		if _, err := dolt(dir, "sql", "-q", q.String()); err != nil {
			return err
		}
	}
	if _, err := dolt(dir, "add", "-A"); err != nil {
		return err
	}
	if _, err := dolt(dir, "commit", "-m", fmt.Sprintf("import %s: %d new transactions", filepath.Base(path), newTxns)); err != nil {
		fmt.Println("nothing new to commit")
	}
	fmt.Printf("imported %d new transactions (%d in journal)\n", newTxns, len(j.Txns))
	return nil
}

func load(dir string) (*kasboek.Journal, error) {
	j := &kasboek.Journal{}
	rows, err := sql(dir, "select path,type,currency from accounts order by path")
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		j.Accounts = append(j.Accounts, kasboek.Account{Path: r[0], Type: r[1], Currency: r[2]})
	}
	rows, err = sql(dir, `select t.id,t.date,t.description,s.account,s.cents,s.currency,s.memo
		from transactions t join splits s on s.txn_id=t.id order by t.date,t.id,s.n`)
	if err != nil {
		return nil, err
	}
	var cur *kasboek.Txn
	var curID string
	for _, r := range rows {
		if r[0] != curID {
			j.Txns = append(j.Txns, kasboek.Txn{Date: r[1], Desc: r[2]})
			cur = &j.Txns[len(j.Txns)-1]
			curID = r[0]
		}
		cents, _ := strconv.ParseInt(r[4], 10, 64)
		cur.Splits = append(cur.Splits, kasboek.Split{Account: r[3], Cents: cents, Currency: r[5], Memo: r[6]})
	}
	return j, j.Validate()
}

// --- Text reports (same view-model as TUI/GUI/WASM) ---

func printBalances(j *kasboek.Journal) {
	for _, b := range j.Summarize().Balances {
		fmt.Printf("%-36s %12s %s\n", b.Path, b.Display, b.Currency)
	}
}

func printRegister(j *kasboek.Journal, prefix string) {
	var running int64
	for _, t := range j.Summarize().Register {
		for _, s := range t.Splits {
			if strings.HasPrefix(s.Account, prefix) {
				running += s.Cents
				fmt.Printf("%s  %-28s %12s  bal %12s\n", t.Date, t.Desc,
					kasboek.FmtCents(j.DisplayCents(s.Account, s.Cents)),
					kasboek.FmtCents(j.DisplayCents(s.Account, running)))
			}
		}
	}
}

func printReport(j *kasboek.Journal) {
	s := j.Summarize()
	section := func(title string, types ...string) int64 {
		fmt.Println(title)
		var total int64
		for _, b := range s.Balances {
			for _, ty := range types {
				if b.Type == ty {
					v := j.DisplayCents(b.Path, b.Cents)
					total += v
					fmt.Printf("  %-34s %12s %s\n", b.Path, b.Display, b.Currency)
				}
			}
		}
		fmt.Printf("  %-34s %12s\n", "Total", kasboek.FmtCents(total))
		return total
	}
	assets := section("Balance sheet — Assets", "asset")
	liabEq := section("Balance sheet — Liabilities + Equity", "liability", "equity")
	income := section("Income statement — Income", "income")
	expenses := section("Income statement — Expenses", "expense")
	fmt.Printf("\nNet income %s; assets - (liabilities+equity) = %s (equals net income when books balance)\n",
		kasboek.FmtCents(income-expenses), kasboek.FmtCents(assets-liabEq))
}
