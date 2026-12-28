package main

import (
	"os"
	"testing"
)

func TestRefuseDirtyFork(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, step := range []string{"seed", "fault"} {
		if err := checkBaseline(step); err != nil {
			t.Fatal(err)
		}
	}
	for _, step := range []string{"seed", "fault", "verify"} {
		if checkBaseline(step) == nil {
			t.Fatalf("accepted %s on dirty fork", step)
		}
	}
	if err := os.Remove(".pilot-fault"); err != nil {
		t.Fatal(err)
	}
	if err := checkBaseline("verify"); err != nil {
		t.Fatal(err)
	}
}
