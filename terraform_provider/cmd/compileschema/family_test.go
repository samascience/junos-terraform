package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestFamilyCommands(t *testing.T) {
	dir := t.TempDir()
	src, err := filepath.Abs("../../patch/testdata/releases")
	if err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(dir, "inputs.json")
	registry := filepath.Join(dir, "es.json.gz")
	out := filepath.Join(dir, "model.bin.gz")
	files := []modelInput{
		{Release: "25.2R1", Schema: filepath.Join(src, "es-25.2R1.json")},
		{Release: "25.4R1.12", Schema: filepath.Join(src, "es-25.4R1.json")},
	}
	raw, err := json.Marshal(files)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"es", input, registry, out}
	if err := familyCommand(args); err != nil {
		t.Fatal(err)
	}
	old, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := familyCommand(args); err != nil {
		t.Fatal(err)
	}
	current, err := os.ReadFile(out)
	if err != nil || !bytes.Equal(old, current) {
		t.Fatalf("rebuilding a released registry changed the model: %v", err)
	}
	export := filepath.Join(dir, "selected.json.gz")
	if err := exportCommand([]string{out, "25.4R1-S4.2", export}); err != nil {
		t.Fatal(err)
	}
	data, err := readArtifact(export)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"terraform-name":"activate_on_local_ports"`)) ||
		!bytes.Contains(data, []byte(`"fingerprint":"family-es-`)) ||
		bytes.Contains(data, []byte(`no-local-switching`)) {
		t.Fatalf("incorrect export: %s", data)
	}
	if err := exportCommand([]string{out, "26.1R1", export}); err == nil {
		t.Fatal("export silently fell back for an unmodeled release")
	}
	if err := familyCommand([]string{"mx", input, registry, out}); err == nil {
		t.Fatal("replaced a different family's registry")
	}
}
