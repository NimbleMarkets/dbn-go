// Copyright (c) 2026 Neomantra Corp

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// addCommandsOnce gives the root command its subcommands, as main does. A
// flag cannot be added twice.
var addCommandsOnce sync.Once

// The command pages of the documentation site link to each other. A plain
// link to another page's Markdown file is a dead link once Hugo has built the
// site, where the page is a directory, so each link is a relref, which Hugo
// resolves and refuses to build when its page is missing.
func TestHugoCommandPagesLinkWithRelrefs(t *testing.T) {
	addCommandsOnce.Do(addCommands)
	dir := t.TempDir()
	docsOutputDir, docsHugo = dir, true
	t.Cleanup(func() { docsOutputDir, docsHugo = "", false })
	if err := runDocsMarkdown(nil, nil); err != nil {
		t.Fatal(err)
	}

	pages, err := filepath.Glob(filepath.Join(dir, "*.md"))
	if err != nil || len(pages) < 2 {
		t.Fatalf("generated %d pages (%v), want the command and its subcommands", len(pages), err)
	}
	link := regexp.MustCompile(`\]\(([^)]*)\)`)
	relref := regexp.MustCompile(`^\{\{< relref "([^"]+\.md)" >\}\}$`)
	links := 0
	for _, page := range pages {
		text, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range link.FindAllStringSubmatch(string(text), -1) {
			target := m[1]
			if strings.Contains(target, "://") {
				continue
			}
			links++
			ref := relref.FindStringSubmatch(target)
			if ref == nil {
				t.Errorf("%s links to %q, which is not a relref to a page", filepath.Base(page), target)
				continue
			}
			if _, err := os.Stat(filepath.Join(dir, ref[1])); err != nil {
				t.Errorf("%s links to %s, which was not generated", filepath.Base(page), ref[1])
			}
		}
	}
	if links == 0 {
		t.Error("the pages have no links to each other")
	}
}

// Without --hugo the pages are plain Markdown, for a reader such as GitHub
// that follows a link to a Markdown file.
func TestPlainCommandPagesLinkToMarkdownFiles(t *testing.T) {
	addCommandsOnce.Do(addCommands)
	dir := t.TempDir()
	docsOutputDir, docsHugo = dir, false
	t.Cleanup(func() { docsOutputDir = "" })
	if err := runDocsMarkdown(nil, nil); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(filepath.Join(dir, "dbn-go-hist.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(text), "](dbn-go-hist_version.md)") || strings.Contains(string(text), "relref") {
		t.Errorf("the plain page does not link to dbn-go-hist_version.md as a file")
	}
}
