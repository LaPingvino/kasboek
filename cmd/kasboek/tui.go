package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"kasboek"
)

// TUI: same view-model as GUI/WASM, keyboard-first. Views: board
// (account cards by type), balances, register, report. Pure state
// machine (key -> render) so it is testable without a terminal.

type tuiState struct {
	j      *kasboek.Journal
	s      *kasboek.Summary
	view   int // 0 board, 1 balances, 2 register, 3 report
	sel    int // selected balance row
	filter string
	quit   bool
}

var tuiViews = []string{"Board", "Balances", "Register", "Report"}

func newTUI(j *kasboek.Journal) *tuiState {
	return &tuiState{j: j, s: j.Summarize()}
}

func (t *tuiState) key(k byte) {
	switch {
	case k == 'q' || k == 3:
		t.quit = true
	case k >= '1' && k <= '4':
		t.view = int(k - '1')
	case k == '\t':
		t.view = (t.view + 1) % len(tuiViews)
	case k == 'j':
		if t.sel < len(t.s.Balances)-1 {
			t.sel++
		}
	case k == 'k':
		if t.sel > 0 {
			t.sel--
		}
	case k == '\r' || k == '\n':
		if len(t.s.Balances) > 0 {
			t.filter = t.s.Balances[t.sel].Path
			t.view = 2
		}
	case k == 'a':
		t.filter = ""
	}
}

func (t *tuiState) render() string {
	var b strings.Builder
	fmt.Fprintf(&b, "kasboek  %d transactions · %s → %s · balanced ✓\n",
		t.s.Txns, t.s.Period[0], t.s.Period[1])
	for i, v := range tuiViews {
		mark := " "
		if i == t.view {
			mark = "*"
		}
		fmt.Fprintf(&b, " %s%d %s", mark, i+1, v)
	}
	b.WriteString("   [j/k move · enter register · a all · q quit]\n\n")
	switch t.view {
	case 0: // board: cards grouped by type, like the GUI board
		for _, ty := range []struct{ id, label string }{
			{"asset", "Assets"}, {"liability", "Liabilities"}, {"equity", "Equity"},
			{"income", "Income"}, {"expense", "Expenses"}} {
			fmt.Fprintf(&b, "%s\n", ty.label)
			for i, r := range t.s.Balances {
				if r.Type != ty.id {
					continue
				}
				cur := " "
				if i == t.sel {
					cur = ">"
				}
				fmt.Fprintf(&b, " %s ┌ %-32s %12s %s ┐\n", cur, r.Path, r.Display, r.Currency)
			}
		}
	case 1:
		for i, r := range t.s.Balances {
			cur := " "
			if i == t.sel {
				cur = ">"
			}
			fmt.Fprintf(&b, "%s %-36s %-10s %12s %s\n", cur, r.Path, r.Type, r.Display, r.Currency)
		}
	case 2:
		if t.filter != "" {
			fmt.Fprintf(&b, "account %s (a = all)\n", t.filter)
		}
		var running int64
		for _, tx := range t.s.Register {
			for _, s := range tx.Splits {
				if t.filter != "" && !strings.HasPrefix(s.Account, t.filter) {
					continue
				}
				running += s.Cents
				fmt.Fprintf(&b, "%s  %-24s %-32s %12s  bal %12s\n", tx.Date, tx.Desc, s.Account,
					kasboek.FmtCents(t.j.DisplayCents(s.Account, s.Cents)),
					kasboek.FmtCents(t.j.DisplayCents(s.Account, running)))
			}
		}
	case 3:
		b.WriteString(t.s.Document)
	}
	return b.String()
}

func runTUI(j *kasboek.Journal, in io.Reader, out io.Writer) error {
	t := newTUI(j)
	tty := false
	if f, ok := in.(*os.File); ok {
		if st, err := f.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
			tty = true
		}
	}
	if tty {
		// Raw-ish mode via stty (no dependency); always restored.
		restore := exec.Command("stty", "-F", "/dev/tty", "sane")
		_ = exec.Command("stty", "-F", "/dev/tty", "-echo", "cbreak").Run()
		defer restore.Run()
	}
	r := bufio.NewReader(in)
	for {
		if tty {
			fmt.Fprint(out, "\x1b[H\x1b[2J")
		}
		fmt.Fprint(out, t.render())
		k, err := r.ReadByte()
		if err != nil {
			return nil // EOF (piped keys exhausted) is a clean exit
		}
		t.key(k)
		if t.quit {
			if tty {
				fmt.Fprintln(out)
			}
			return nil
		}
	}
}
