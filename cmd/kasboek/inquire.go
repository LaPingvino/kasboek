package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"kasboek"
)

// InQuire is the report dependency: kasboek emits exact .dj, InQuire
// checks it and renders/converts to PDF/DOCX/ODT/EPUB/HTML. GnuCash
// needed Scheme for this; kasboek needs a document tool that already
// has tests.

func findInquire() (string, error) {
	if p := os.Getenv("KASBOEK_INQUIRE"); p != "" {
		return p, nil
	}
	if p, err := exec.LookPath("inquire"); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	p := filepath.Join(home, "go", "bin", "inquire")
	if _, err := os.Stat(p); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("inquire not found (set KASBOEK_INQUIRE); the .dj report itself needs no dependency: kasboek document <src> -o report.dj")
}

func writeDocument(j *kasboek.Journal, out string) error {
	dj := j.RenderDocument()
	if strings.HasSuffix(out, ".dj") {
		if err := os.WriteFile(out, []byte(dj), 0o644); err != nil {
			return err
		}
		fmt.Println("wrote", out)
		return nil
	}
	inq, err := findInquire()
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp("", "kasboek-report-*.dj")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(dj); err != nil {
		return err
	}
	tmp.Close()
	run := func(args ...string) error {
		cmd := exec.Command(inq, args...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("inquire %s: %w", strings.Join(args, " "), err)
		}
		return nil
	}
	if err := run("check", tmp.Name()); err != nil {
		return err
	}
	if strings.HasSuffix(out, ".pdf") {
		if err := run("render", tmp.Name(), "-o", out); err != nil {
			return err
		}
	} else {
		if err := run("convert", tmp.Name(), out); err != nil {
			return err
		}
	}
	fmt.Println("wrote", out, "(via InQuire, checked)")
	return nil
}
