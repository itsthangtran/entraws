package usererr

import (
	"errors"
	"fmt"
	"testing"
)

func TestWrapMatchesButHidesTheCause(t *testing.T) {
	cause := errors.New("raw detail")
	err := fmt.Errorf("outer: %w", Wrap(cause, "Cannot read %s.", "x"))
	var shown *Error
	if !errors.As(err, &shown) || shown.Error() != "Cannot read x." {
		t.Fatalf("got %v", shown)
	}
	if !errors.Is(err, cause) {
		t.Fatal("the cause does not match")
	}
}
