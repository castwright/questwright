package look

import (
	"strings"
	"testing"
)

// A Content-Security-Policy only lets the stylesheet in if the page has exactly
// what was hashed.
func TestPageHasTheStylesheetAsItWasHashed(t *testing.T) {
	var b strings.Builder
	if err := Page("x", "{{.}}", "<h1>{{.}}</h1>", nil).Execute(&b, "hi"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "<style>"+CSS+"</style>") {
		t.Error("the stylesheet changed on its way into the page")
	}
	for _, s := range []string{"<title>questwright — hi</title>", "<h1>hi</h1>", `class="brand" href="/"`, "AGPL-3.0"} {
		if !strings.Contains(b.String(), s) {
			t.Errorf("no %s", s)
		}
	}
}
