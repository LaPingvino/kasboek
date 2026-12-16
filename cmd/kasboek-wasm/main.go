//go:build js && wasm

// WASM frontend: the exact kasboek core in the browser, for GitHub
// Pages (scripts/build-web.sh). The book never leaves the browser —
// journal text in localStorage, validation by the same Go code the
// CLI/TUI/GUI run. Exposes kasboekEvaluate(text) and kasboekImport(name, text, existing) -> JSON.
package main

import (
	"encoding/json"
	"syscall/js"

	"kasboek"
)

func evaluate(_ js.Value, args []js.Value) any {
	if len(args) != 1 {
		return `{"ok":false,"error":"kasboekEvaluate(journalText)"}`
	}
	s, err := kasboek.Evaluate(args[0].String())
	if err != nil {
		b, _ := json.Marshal(map[string]any{"ok": false, "error": err.Error()})
		return string(b)
	}
	b, _ := json.Marshal(map[string]any{"ok": true, "summary": s})
	return string(b)
}

func importFile(_ js.Value, args []js.Value) any {
	if len(args) != 3 {
		return `{"ok":false,"error":"kasboekImport(name, text, existingJournal)"}`
	}
	out, err := kasboek.ImportText(args[0].String(), args[1].String(), args[2].String(), kasboek.ImportOptions{})
	if err != nil {
		b, _ := json.Marshal(map[string]any{"ok": false, "error": err.Error()})
		return string(b)
	}
	b, _ := json.Marshal(map[string]any{"ok": true, "journal": out})
	return string(b)
}

func main() {
	js.Global().Set("kasboekEvaluate", js.FuncOf(evaluate))
	js.Global().Set("kasboekImport", js.FuncOf(importFile))
	select {} // keep the runtime alive for callbacks
}
