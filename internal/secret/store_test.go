package secret

import (
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/itsthangtran/entraws/internal/usererr"
)

const sleepVariable = "ENTRAWS_TEST_SLEEP"

// The test binary run again stands in for a store that does not answer.
func TestMain(m *testing.M) {
	if os.Getenv(sleepVariable) != "" {
		time.Sleep(time.Minute)
	}
	os.Exit(m.Run())
}

func testAccount(t *testing.T) string {
	account := "entraws-test-" + rand.Text()
	t.Cleanup(func() {
		switch runtime.GOOS {
		case "darwin":
			_ = exec.Command("/usr/bin/security", "delete-generic-password", "-s", service, "-a", account).Run()
		case "linux":
			_ = exec.Command("secret-tool", "clear", "service", service, "account", account).Run()
		}
	})
	return account
}

func TestStoresOverwritesAndRefusesValues(t *testing.T) {
	ctx, store, account := t.Context(), New(t.TempDir()), testAccount(t)
	expect := func(want string, wantFound bool) {
		t.Helper()
		got, found, err := store.Get(ctx, account)
		if err != nil || found != wantFound || got != want {
			t.Fatalf("got %d bytes, %t, %v", len(got), found, err)
		}
	}
	expect("", false)
	long := strings.Repeat("x", 3900)
	for _, value := range []string{"AKIA|a+b/c=|tok|2026-01-02T03:04:05.000Z|0f", long} {
		if err := store.Set(ctx, account, value); err != nil {
			t.Fatal(err)
		}
		expect(value, true)
	}
	for _, bad := range []string{`a"b`, "a b", "a\nb", `a\b`, "é", ""} {
		var shown *usererr.Error
		if err := store.Set(ctx, account, bad); !errors.As(err, &shown) {
			t.Errorf("%q: got %v", bad, err)
		}
	}
	if runtime.GOOS != "windows" {
		if err := store.Set(ctx, account, strings.Repeat("x", 8192)); err == nil || !strings.Contains(err.Error(), "too long") {
			t.Errorf("got %v", err)
		}
	}
	expect(long, true)
}
