package envkv_test

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"uci_hub/internal/envkv"
)

func TestParseLiteralAndCopied(t *testing.T) {
	t.Setenv("HOME_COPY_TEST", "/home/u")
	got, err := envkv.Parse([]string{
		"http_proxy=http://127.0.0.1:1080",
		"https_proxy=http://user:p@ss=word@h:1080", // only the first '=' splits
		"empty=",
		"HOME_COPY_TEST",
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := []string{
		"http_proxy=http://127.0.0.1:1080",
		"https_proxy=http://user:p@ss=word@h:1080",
		"empty=",
		"HOME_COPY_TEST=/home/u",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse = %q, want %q", got, want)
	}
}

func TestParseRejectsEmptyKey(t *testing.T) {
	for _, raw := range []string{"", "=v", "  "} {
		if _, err := envkv.Parse([]string{raw}); err == nil {
			t.Fatalf("Parse(%q) accepted an empty key", raw)
		}
	}
}

func TestParseLastWinsInPlace(t *testing.T) {
	got, err := envkv.Parse([]string{"A=1", "B=2", "A=3"})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if want := []string{"A=3", "B=2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse = %q, want %q", got, want)
	}
}

func TestMerge(t *testing.T) {
	got, err := envkv.Merge([]string{"NO_PROXY=lan", "http_proxy=old"}, []string{"http_proxy=new", "C=3"})
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if want := []string{"NO_PROXY=lan", "http_proxy=new", "C=3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Merge = %q, want %q", got, want)
	}
	base := []string{"X=1"}
	same, err := envkv.Merge(base, nil)
	if err != nil || !reflect.DeepEqual(same, base) {
		t.Fatalf("Merge(nil) = %q, %v", same, err)
	}
}

func TestApplySetsEnvironment(t *testing.T) {
	t.Setenv("UCI_HUB_ENVKV_TEST", "before")
	if err := envkv.Apply([]string{"UCI_HUB_ENVKV_TEST=after"}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got := os.Getenv("UCI_HUB_ENVKV_TEST"); got != "after" {
		t.Fatalf("env = %q", got)
	}
	if err := envkv.Apply([]string{"noequals"}); err == nil || !strings.Contains(err.Error(), "KEY=VALUE") {
		t.Fatalf("Apply accepted a malformed entry: %v", err)
	}
}

func TestNames(t *testing.T) {
	if got := strings.Join(envkv.Names([]string{"a=1", "b="}), ","); got != "a,b" {
		t.Fatalf("Names = %q", got)
	}
}
