package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

// Silo reads the catalog with encoding/json, so the real manifest must
// survive that.
func TestBuild(t *testing.T) {
	source, err := os.ReadFile("../../manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	content := []byte("binary")
	file := filepath.Join(t.TempDir(), "plugin-linux-amd64")
	if err := os.WriteFile(file, content, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := build(source, "9.8.7", "https://github.com/o/r", []string{file})
	if err != nil {
		t.Fatal(err)
	}
	var catalog struct{ Plugins []entry }
	if err := json.Unmarshal(out, &catalog); err != nil {
		t.Fatal(err)
	}
	got := catalog.Plugins[0]
	sum := sha256.Sum256(content)
	want := binary{"https://github.com/o/r/releases/download/v9.8.7/plugin-linux-amd64", hex.EncodeToString(sum[:])}
	if got.Manifest.GetVersion() != "9.8.7" || got.Binaries["linux/amd64"] != want {
		t.Fatalf("entry = %+v", got)
	}
	field := got.Manifest.GetGlobalConfigSchema()[0].GetAdminForm().GetFields()[1]
	if field.GetControl() != pluginv1.AdminFormControl_ADMIN_FORM_CONTROL_PASSWORD || !field.GetSecret() {
		t.Fatalf("field = %+v", field)
	}
}
