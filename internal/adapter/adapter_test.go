package adapter

import (
	"slices"
	"testing"
)

func TestChanges(t *testing.T) {
	var c Changes
	if got := c.Take(); len(got) != 0 {
		t.Fatalf("nothing changed, but Take = %q", got)
	}
	c.Rebind("#B")
	c.Rebind("#a")
	c.Rebind("#b")
	<-c.Pending() // once, however many there are
	if got := c.Take(); !slices.Equal(got, []string{"#a", "#b"}) {
		t.Fatalf("Take = %q", got)
	}
	select {
	case <-c.Pending():
		t.Fatal("still pending after Take")
	default:
	}
	c.Rebind("#c")
	<-c.Pending()
	if got := c.Take(); !slices.Equal(got, []string{"#c"}) {
		t.Fatalf("Take = %q", got)
	}
}
