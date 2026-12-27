package main

import (
	"context"
	"testing"
)

func TestNoEngineStats(t *testing.T) {
	e := NewEngine("", "", "")
	if _, err := e.StatusSnapshot(context.Background()); err == nil {
		t.Fatal("fake zero status accepted")
	}
	if _, err := e.ListEntries(context.Background(), "--not-real", ""); err == nil {
		t.Fatal("invalid remote accepted")
	}
}
func TestSizeText(t *testing.T) {
	for n, want := range map[int64]string{-1: "未知", 0: "0 B", 1024: "1.0 KiB", 1048576: "1.0 MiB"} {
		if got := sizeText(n); got != want {
			t.Fatalf("%d: %s", n, got)
		}
	}
}
