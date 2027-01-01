package main

import (
	"os/exec"
	"strings"
	"testing"
)

// Catches: the sign-in without a password, or a pretended server, in the program that goes to production.
func TestNoDevelopmentMode(t *testing.T) {
	deps := func(tags string) string {
		out, err := exec.Command("go", "list", "-deps", "-tags", tags, ".").Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	if strings.Contains(deps(""), "/panel/internal/fake") {
		t.Error("the production build has the development mode in it")
	}
	if !strings.Contains(deps("dev"), "/panel/internal/fake") {
		t.Error("this test looks for the wrong package")
	}
}
