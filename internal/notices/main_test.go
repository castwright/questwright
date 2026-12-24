package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every module in the binaries has its license in the file, on any target.
func TestEverythingWeShipIsCovered(t *testing.T) {
	var out strings.Builder
	if err := run(&out, "../../cmd/..."); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"The Go standard library", "github.com/redis/go-redis/v9 ", "github.com/jackc/pgx/v5 ", "github.com/jackc/puddle/v2 ", "modernc.org/sqlite ", "(LICENSE-SQLITE)",
		"go.yaml.in/yaml/v3 ", "(NOTICE)", // Apache-2.0 asks for the NOTICE by name
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("nothing for %q", want)
		}
	}
	for _, not := range []string{"github.com/alicebob/miniredis", "github.com/castwright/questwright "} {
		if strings.Contains(out.String(), not) {
			t.Errorf("%q is in there, but it's a test dependency or ours", not)
		}
	}
}

func TestMissingLicenseIsAnError(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "license.go"), []byte("package x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := write(io.Discard, module{"example.com/x", "v1.0.0", dir}); err == nil {
		t.Fatal("a module with no license file passed")
	}
}
