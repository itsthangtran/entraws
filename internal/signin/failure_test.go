package signin

import (
	"os"
	"testing"
)

func lastFailure(t *testing.T, dir, profile string) *failure {
	t.Helper()
	last, err := readFailure(dir, profile)
	if err != nil {
		t.Fatal(err)
	}
	return last
}

func record(t *testing.T, dir, message string, cooldown bool) {
	t.Helper()
	if err := recordFailure(dir, "stage", message, cooldown); err != nil {
		t.Fatal(err)
	}
}

func TestKeepsTheLastFailureOfEachProfile(t *testing.T) {
	dir := t.TempDir()
	record(t, dir, "one", false)
	first := lastFailure(t, dir, "stage")
	record(t, dir, "two", true)
	second := lastFailure(t, dir, "stage")
	if second.Message != "two" || !second.Cooldown || second.ID == first.ID {
		t.Fatalf("got %+v after %+v", second, first)
	}
	if other := lastFailure(t, dir, "prod"); other != nil {
		t.Fatalf("got %+v", other)
	}
	for range 2 {
		if err := clearFailure(dir, "stage"); err != nil {
			t.Fatal(err)
		}
	}
	if last := lastFailure(t, dir, "stage"); last != nil {
		t.Fatalf("got %+v", last)
	}
}

func TestReadsAFailureOfEarlierVersions(t *testing.T) {
	dir := t.TempDir()
	text := `{"id":"7b1f3c52-6a39-4f0e-9a55-0c9a8f4b1d2e","at":1798034199643,"message":"Sign-in timed out.","cooldown":true}`
	if err := os.WriteFile(failurePath(dir, "stage"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	want := failure{"7b1f3c52-6a39-4f0e-9a55-0c9a8f4b1d2e", 1798034199643, "Sign-in timed out.", true}
	if last := lastFailure(t, dir, "stage"); last == nil || *last != want {
		t.Fatalf("got %+v", last)
	}
}
