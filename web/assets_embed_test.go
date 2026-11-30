//go:build embedweb

package web

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

var localAssetRef = regexp.MustCompile(`(?:src|href)="(/[^"?#]+)[^"]*"`)

func TestEmbeddedAssetsContainBuiltFrontend(t *testing.T) {
	assets := Assets()
	if assets == nil {
		t.Fatal("Assets() returned nil under embedweb build")
	}

	indexBytes, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		t.Fatalf("read embedded index.html: %v", err)
	}
	indexHTML := string(indexBytes)
	if !strings.Contains(indexHTML, "<title>Shinona</title>") {
		t.Fatalf("unexpected embedded index.html: %s", indexHTML)
	}

	matches := localAssetRef.FindAllStringSubmatch(indexHTML, -1)
	if len(matches) == 0 {
		t.Fatal("no local src/href references found in embedded index.html")
	}
	for _, match := range matches {
		rel := strings.TrimPrefix(match[1], "/")
		info, err := fs.Stat(assets, rel)
		if err != nil {
			t.Fatalf("stat embedded asset %q referenced in index.html: %v", rel, err)
		}
		if info.IsDir() || info.Size() == 0 {
			t.Fatalf("embedded asset %q must be a non-empty regular file (dir=%t size=%d)", rel, info.IsDir(), info.Size())
		}
	}

	entries, err := fs.ReadDir(assets, "assets")
	if err != nil {
		t.Fatalf("read embedded assets directory: %v", err)
	}
	var hasJS, hasCSS bool
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if strings.HasSuffix(entry.Name(), ".js") {
			hasJS = true
		}
		if strings.HasSuffix(entry.Name(), ".css") {
			hasCSS = true
		}
	}
	if !hasJS || !hasCSS {
		t.Fatalf("embedded assets directory missing bundles (hasJS=%t hasCSS=%t)", hasJS, hasCSS)
	}
}
