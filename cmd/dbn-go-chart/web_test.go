// Copyright (c) 2026 Neomantra Corp

package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The web page draws with the ECharts build that the command's HTML output
// loads, so a chart on the page is the chart in the file.
func TestWebPageLoadsTheSameECharts(t *testing.T) {
	page, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), `<script src="`+echartsURL+`"></script>`) {
		t.Errorf("web/index.html does not load %s", echartsURL)
	}
}

// The page's file input has no accept list. Which files a list of extensions
// lets through is the system's to decide, and it can leave a file named
// .dbn.zst greyed out in the dialog.
func TestWebPageFileInputOffersEveryFile(t *testing.T) {
	page, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	input := regexp.MustCompile(`<input[^>]*type="file"[^>]*>`).FindString(string(page))
	if input == "" {
		t.Fatal("web/index.html has no file input")
	}
	if strings.Contains(input, "accept") {
		t.Errorf("the file input limits what can be chosen: %s", input)
	}
}
