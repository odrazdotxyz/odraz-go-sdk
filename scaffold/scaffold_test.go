package scaffold_test

import (
	"testing"

	"github.com/odrazdotxyz/odraz-go-sdk/scaffold"
)

func TestDir(t *testing.T) {
	if scaffold.Dir != "/.odraz" {
		t.Errorf("Dir = %q", scaffold.Dir)
	}
}

func TestInside(t *testing.T) {
	for p, want := range map[string]bool{
		"/.odraz":               true,
		"/.odraz/manifest.json": true,
		"/.ODRAZ/x":             true, // some servers fold case
		"/a/../.odraz/x":        true, // cleaned first
		"//.odraz//favorites/x": true,
		"/.odraz2":              false,
		"/.odrazx/y":            false,
		"/a/.odraz":             false,
		"/":                     false,
		"/Pictures/a.jpg":       false,
		"../.odraz":             true, // cannot be cleaned: not ours to touch
		"/..":                   true,
		"":                      true,
	} {
		if got := scaffold.Inside(p); got != want {
			t.Errorf("Inside(%q) = %v, want %v", p, got, want)
		}
	}
}
