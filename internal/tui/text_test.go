package tui

import (
	"reflect"
	"testing"
)

func TestWordWrapping(t *testing.T) {
	got := wrapWords("Relay delegates tasks across harnesses", 16)
	want := []string{"Relay delegates", "tasks across", "harnesses"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("wrapWords = %q, want %q", got, want)
	}
	broken := wrapWords("abcdefghij", 4)
	wantBroken := []string{"abcd", "efgh", "ij"}
	if !reflect.DeepEqual(broken, wantBroken) {
		t.Fatalf("long token wrap = %q, want %q", broken, wantBroken)
	}
}
