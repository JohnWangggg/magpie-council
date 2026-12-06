package main

import (
	"encoding/json"
	"os"
	"testing"
)

func TestBundleVerifyRefusesHTMLForBadBundle(t *testing.T) {
	dataDir, out := bundleFixture(t)
	if err := runBundleCLI([]string{"--data-dir", dataDir, "--out", out, "bundle-1"}); err != nil {
		t.Fatal(err)
	}
	manifest, files, err := readBundle(out)
	if err != nil {
		t.Fatal(err)
	}
	files["adr.md"] = append(files["adr.md"], []byte("\ntampered\n")...)
	delete(files, "manifest.json")
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	broken := t.TempDir() + "/broken.zip"
	if err := writeBundle(broken, manifestJSON, files); err != nil {
		t.Fatal(err)
	}
	htmlPath := t.TempDir() + "/receipt.html"
	if err := runBundleVerifyCLI([]string{broken, "--html", htmlPath}); err == nil {
		t.Fatal("expected verification to fail")
	}
	if _, err := os.Stat(htmlPath); err == nil {
		t.Fatal("a failed verification must not leave a receipt that looks trustworthy")
	}
}
