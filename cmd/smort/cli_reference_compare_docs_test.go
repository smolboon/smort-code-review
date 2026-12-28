// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIReferenceDocumentsSessionCompare(t *testing.T) {
	for _, locale := range []string{"en"} {
		t.Run(locale, func(t *testing.T) {
			path := filepath.Join("..", "..", "pages", "src", "content", "docs", locale, "cli-reference.md")
			body, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			for _, want := range []string{
				"`smort session compare <before> <after>`", // command-summary table row
				"### `smort session compare`",              // reference section
				"`smort session diff <before> <after>`",    // alias
				"not_reviewed",                             // the JSON bucket that is easy to forget
			} {
				if !strings.Contains(string(body), want) {
					t.Errorf("%s: missing %q", path, want)
				}
			}
		})
	}
}

func TestCLIReferenceDocumentsSessionExport(t *testing.T) {
	for _, locale := range []string{"en"} {
		t.Run(locale, func(t *testing.T) {
			path := filepath.Join("..", "..", "pages", "src", "content", "docs", locale, "cli-reference.md")
			body, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			for _, want := range []string{
				"`smort session export [id]`",         // command-summary table row
				"### `smort session export`",          // reference section
				"smort session export -o review.html", // the no-id form, which is the default
				"`--output <path>`",                   // the flag that makes it archivable
			} {
				if !strings.Contains(string(body), want) {
					t.Errorf("%s: missing %q", path, want)
				}
			}
		})
	}
}

func TestCLIReferenceUsesSubtaskUnit(t *testing.T) {
	type localePin struct {
		locale string
		term   string
	}
	pins := []localePin{
		{locale: "en", term: "subtask"},
	}
	flags := []string{
		"`--no-filter`",
		"`--concurrency <n>`",
		"`--timeout <minutes>`",
		"`--max-tools <n>`",
		"`--max-tokens <n>`",
	}
	leakedConcurrencyUnits := []string{
		"file group", "file groups", "files reviewed", "file scans",
	}

	for _, pin := range pins {
		t.Run(pin.locale, func(t *testing.T) {
			path := filepath.Join("..", "..", "pages", "src", "content", "docs", pin.locale, "cli-reference.md")
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			body := string(raw)
			for _, flag := range flags {
				row, ok := findFlagRow(body, flag)
				if !ok {
					t.Errorf("%s: missing flag row %q", path, flag)
					continue
				}
				if !strings.Contains(row, pin.term) {
					t.Errorf("%s: row %q does not use %q", path, row, pin.term)
				}
				if flag == "`--concurrency <n>`" {
					for _, leaked := range leakedConcurrencyUnits {
						if strings.Contains(row, leaked) {
							t.Errorf("%s: --concurrency still describes a file/file-group count (%q): %s", path, leaked, row)
						}
					}
				}
			}
		})
	}
}

func findFlagRow(body, flag string) (string, bool) {
	for line := range strings.SplitSeq(body, "\n") {
		row, ok := strings.CutPrefix(strings.TrimSpace(line), "|")
		if !ok {
			continue
		}
		cell, _, ok := strings.Cut(row, "|")
		if ok && strings.TrimSpace(cell) == flag {
			return line, true
		}
	}
	return "", false
}

func TestCLIReferenceDocumentsSessionRm(t *testing.T) {
	for _, locale := range []string{"en"} {
		t.Run(locale, func(t *testing.T) {
			path := filepath.Join("..", "..", "pages", "src", "content", "docs", locale, "cli-reference.md")
			body, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			for _, want := range []string{
				"`smort session rm <id>`",                                     // command-summary table row
				"### `smort session rm`",                                      // reference section
				"`smort session delete <id>`",                                 // alias
				"smort session rm 9f2c1b4a-7e35-4d61-b2f0-6c8a41d9e72b --yes", // the flag in use, with an id shaped like a real one
				"`--yes`", // the flag itself, however the locale punctuates the row
				"`-y`",    // and its shorthand
				"stdin",   // the non-interactive rule
			} {
				if !strings.Contains(string(body), want) {
					t.Errorf("%s: missing %q", path, want)
				}
			}
		})
	}
}
