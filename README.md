# kasboek — GnuCash model, InQuire discipline, Dolt store (prototype, 2026-12-16)

Joop's idea: GnuCash's double-entry approach is right, but it's a desktop
pain and not cloud. Write a CLI the InQuire way — exact text source,
deterministic validation, tests — and fit it to Dolt.

## Verdict: the fit is unusually good

- **Double-entry is relational.** Accounts, transactions, splits are three
  tables. GnuCash itself already has a SQL backend; the model was never
  the problem, the desktop file was.
- **Dolt gives the cloud part for free:** versioned commits (every import
  is a commit with a row-level diff), branches, merge, remotes
  (DoltHub private repo, or a self-hosted `dolt sql-server` / remote on
  the VPS), and SQL for any report GnuCash would need a GUI dialog for.
- **Content-hash transaction IDs** (sha256 of date+desc+splits) are the
  key trick: the same transaction entered on phone and laptop gets the
  same ID, so merges dedupe instead of doubling. Re-import is a no-op
  (verified). This is the thing that makes multi-device bookkeeping safe.
- **Text journal as editable source** (`.journal`), like `.dj` for
  InQuire: diffable, greppable, hand-fixable, round-trips through the
  store (`export` → `check` verified). Amounts are integer cents
  everywhere; no floats; unbalanced or cross-currency-unbalanced
  transactions are rejected at parse time, before they can reach Dolt.

## What works now (all verified 2026-12-16)

```
kasboek init <dir>                 create Dolt book + schema
kasboek check <journal>            parse + validate only
kasboek convert <file|-> [flags]   bank export -> journal text
kasboek import <dir> <file|->      idempotent import, one Dolt commit
kasboek balance <dir>              GnuCash sign display (credit-normal +)
kasboek register <dir> <prefix>    running balance per account
kasboek report <dir>               balance sheet + income statement
kasboek document <dir|journal> [-o out.pdf|.docx|.dj]  InQuire-checked report
kasboek export <dir>               canonical journal text
go test ./...                      core + frontend tests: balance, unbalanced rejected,
                                   per-currency balance, round-trip,
                                   hash stable across split order, exact cents,
                                   document totals/escaping/per-currency
```

Demo: `./kasboek init demo-book && ./kasboek import demo-book sample.journal`
(generic sample data, not real finances).

## Wired into InQuire (2026-12-16)

The report layer is coupled, not Scheme: `kasboek document` emits an
InQuire `.dj` — balance sheet, income statement, balance check and the
full split register as exact tables, per currency (currencies are never
added together), Djot-escaped, GnuCash sign display in the sections and
raw debit+/credit− in the register so each transaction sums to zero
visibly. InQuire then does what it is for:

```
kasboek document demo-book > report.dj
inquire check report.dj                 # ok
inquire render report.dj -o report.pdf  # 2 pages on the sample
inquire convert report.dj report.docx   # same source, any format
```

Verified end to end on the sample: journal file and Dolt book produce
byte-identical `.dj`; `inquire check` passes; PDF rendered and both
pages eyeballed (a sign ambiguity in the register was caught that way
and fixed); DOCX conversion works. The `.dj` is a derived artefact —
regenerate it, never hand-edit totals. Styling is InQuire's default
for now; a kasboek style bundle (`.inq` with house styles, invoice
template via `inquire merge --data`) is the natural next coupling step,
not yet built.

## Accolade-style: one core, every face (2026-12-16)

Like Accolade on Lexington: package `kasboek` is the exact core
(model, validation, view-model, InQuire .dj); frontends are thin and
none reimplements accounting.

```
cmd/kasboek/        CLI (init/check/add/import/balance/register/report/export)
                    TUI  kasboek tui <dir|journal>   board/balances/register/report, j/k, enter, q
                    GUI  kasboek gui <dir|journal>   web GUI on 127.0.0.1:8765
cmd/kasboek-wasm/   the same core compiled to WebAssembly
web/index.html      the GUI: Board (account cards by type, click -> register),
                    Balances, Register, Journal editor, Report (.dj),
                    add-transaction form, open/download journal + .dj
```

The GUI page is transport-agnostic: locally it POSTs journal text to
`/api/evaluate`; on GitHub Pages the identical page calls
`kasboekEvaluate()` in WASM. The book stays in the browser
(localStorage), Accolade-on-Pages style — Pages serves only static
files. Reports still leave through InQuire:
`kasboek document book.journal -o report.pdf` writes the .dj, runs
`inquire check`, then renders (PDF) or converts (DOCX/ODT/EPUB/HTML);
`-o report.dj` needs no InQuire install. `KASBOEK_INQUIRE` overrides
the binary lookup.

### WASM on Pages

```
sh scripts/build-web.sh _site   # index.html + sample.journal + kasboek.wasm + wasm_exec.js
.github/workflows/pages.yml     # test, build, deploy-pages from main (Accolade's shape)
```

Verified locally 2026-12-16: `go vet` + `go test ./...` green (core,
TUI state machine, GUI API incl. unbalanced rejection); CLI/TUI/add
exercised on the sample; `document -o report.pdf` InQuire-checked,
2 pages; GUI served and `/api/evaluate` answered; `_site` built
(wasm 3.4 MB uncompressed) and the WASM core run headless in Node:
sample evaluates (6 txns, 8 board rows), unbalanced journal rejected
with the same error as the CLI. Live on GitHub Pages (from `main`,
via GitHub Actions): https://lapingvino.github.io/kasboek/

## Import plug: bank exports, no vendor integrations (2026-12-16)

One plug instead of N integrations: a statement file in, exact
journal out, content-hash IDs make re-importing overlapping
statements a no-op (verified against a Dolt book: second import of
the same CSV adds 0 transactions).

Formats (auto-detected by extension, then content): **CSV/TSV**
(generic bank export — `;`/`,`/tab, EU `1.234,56` or US `1,234.56`,
day-first or ISO dates, signed amount or debit/credit columns,
PT/NL/EN/ES/FR header aliases), **OFX/QFX**, **QIF** (categories
become accounts), **MT940**, **CAMT.053 XML**, **JSON** (simple rows
or explicit splits), and kasboek `.journal` itself. Positive amount
= money into `--account` (default `Assets:Bank:Checking`); the
counterpart is the file's category, else the first matching
`--rule pattern=Account:Path`, else `--counterpart`, else
Income/Expenses:Uncategorized by sign. Bank references (FITID,
CAMT refs, CSV reference column) are kept as split memos, which
strengthens dedupe. Sub-cent amounts are rejected, never rounded.

```
kasboek convert statement.csv --rule coffee=Expenses:Food:Coffee
kasboek convert statement.ofx --into book.journal -o book.journal  # merge, dedupe overlap
kasboek import my-book statement.sta --account Assets:Bank:Savings
cat statement.csv | kasboek convert - > book.journal
kasboek export my-book --format json|csv   # and back out again
```

Banks whose CSV headers autodetection misses get a small mapping
file (`--map examples/import-mapping.json`): column names or
numbers, delimiter, date layout, junk rows to skip, rules. Every
face takes the plug: CLI `convert`/`import`, `check`/`balance`/
`report`/`document`/`tui`/`gui` accept any importable file, the web
GUI/Pages open dialog accepts bank exports and merges them into the
current book in the browser (WASM `kasboekImport`, local GUI
`/api/import`). Not covered: GnuCash XML/SQLite (below), PDF
statements, live bank feeds (PSD2) — a daily statement download +
re-import is the substitute, and dedupe makes it safe.

## Honest limits / next steps, in order

1. **No GnuCash import yet** (bank exports are in, above). Real
   migration = parse GnuCash XML (or its SQLite backend) into the
   journal model. Doable, mechanical — and the moment of truth for
   real data.
2. **Editing existing transactions** is append-only in spirit: fix the
   journal and re-import adds the corrected txn but doesn't remove the
   wrong one. Needs an explicit `void`/supersede model — Dolt history
   makes this auditable, which is better than GnuCash's silent edits,
   but it must be designed, not improvised.
3. **Multi-currency** balances per currency (enforced), but no price
   table / FX conversion in reports yet. GnuCash's commodity model is
   the part worth copying carefully.
4. **Reconciliation, scheduled transactions, budgets:** not present.
   Reconciliation is a flag on splits + a statement balance check;
   scheduled txns are a journal template + cron. Both fit the model.
5. **Cloud sync** is Dolt's, untested here: push/pull to a private
   remote. Conflict case = same account edited two ways; content-hash
   IDs make transaction conflicts rare, account renames are the sharp edge.
6. CLI shells out to the `dolt` binary (no driver dependency). Fine for
   a prototype; a real version might use the MySQL wire protocol against
   `dolt sql-server` for speed.
7. **GnuCash's Scheme (Guile) is its report/customisation layer**, not
   the accounting engine: reports are Scheme, interpreted by Guile at
   runtime. So a GnuCash import migrates data, not custom reports —
   kasboek's equivalent is SQL over Dolt for queries plus InQuire
   `.dj` documents for reports (wired up above), and no embedded
   interpreter is needed unless a report outgrows both. (Scheme part
   checked against the GnuCash wiki, 2026-12-16.)

## Opinion

Worth continuing. The three pieces genuinely compose: GnuCash's model
was always a database wearing a desktop app; InQuire's text-source +
exact-validation discipline fixes the "mystery state in a binary file"
problem; Dolt supplies exactly the versioning/sync GnuCash lacks, and
Joop already runs Dolt-shaped projects. The risk is not technical, it's
scope: GnuCash has 25 years of reports, tax lots, and OFX import. A
personal kasboek doesn't need them — it needs import, void, reconcile,
and sync, in that order.
