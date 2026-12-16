package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"kasboek"
)

// GUI: the same web/index.html the WASM/Pages build ships. Locally it
// talks to /api/evaluate; on Pages the identical page calls the WASM
// core instead. One GUI, two transports, zero accounting in JS.

func guiHandler(initial string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(kasboek.IndexHTML)
	})
	mux.HandleFunc("/sample.journal", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, initial)
	})
	mux.HandleFunc("/api/evaluate", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST journal text", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		s, err := kasboek.Evaluate(string(body))
		if err != nil {
			json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "summary": s})
	})
	mux.HandleFunc("/api/import", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST {name,text,existing}", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Name     string `json:"name"`
			Text     string `json:"text"`
			Existing string `json:"existing"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		out, err := kasboek.ImportText(req.Name, req.Text, req.Existing, kasboek.ImportOptions{})
		if err != nil {
			json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "journal": out})
	})
	// No kasboek.wasm locally: 404 makes the page fall back to the API.
	return mux
}

func runGUI(source, addr string) error {
	j, err := loadSource(source)
	if err != nil {
		return err
	}
	initial := j.Render()
	fmt.Printf("kasboek gui: http://%s/  (Ctrl+C stops; book stays on this machine)\n", addr)
	return http.ListenAndServe(addr, guiHandler(initial))
}
