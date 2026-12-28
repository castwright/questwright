package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// Castwright refuses a hello whose version isn't the manifest's, and
// release-please is what bumps it. This catches the marker going missing.
func TestManifestVersionIsTheRelease(t *testing.T) {
	data, err := os.ReadFile("../../.release-please-manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var released map[string]string
	if err := json.Unmarshal(data, &released); err != nil {
		t.Fatal(err)
	}
	if v := version(); v != released["."] {
		t.Errorf("manifest version = %q, released = %q", v, released["."])
	}
	if !strings.Contains(manifest, "x-release-please-version") {
		t.Error("the version line lost its x-release-please-version marker")
	}
}

func TestManifestAsksForLittle(t *testing.T) {
	if !strings.Contains(manifest, `permissions = ["events:read", "state:read"]`) {
		t.Error("the plugin should only ask to read events and whether the stream is live")
	}
}
