//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadHeadLines(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("x", 10000) // longer than the bufio buffer
	path := filepath.Join(dir, "f")
	if err := os.WriteFile(path, []byte("a\n"+long+"\nc\nd"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		n    int
		want string
	}{
		{0, ""},
		{1, "a\n"},
		{2, "a\n" + long + "\n"},
		{4, "a\n" + long + "\nc\nd"},
		{9, "a\n" + long + "\nc\nd"},
	}
	for _, c := range cases {
		got, err := readHeadLines(path, c.n)
		if err != nil {
			t.Fatalf("n=%d: %v", c.n, err)
		}
		if got != c.want {
			t.Errorf("n=%d: got %d bytes, want %d", c.n, len(got), len(c.want))
		}
	}
	if _, err := readHeadLines(filepath.Join(dir, "missing"), 1); err == nil {
		t.Error("missing file: want error")
	}
}

func TestWriteFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if err := writeFile(path, "it's", false); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(path, " ok", true); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "it's ok" {
		t.Fatalf("after append: %q", got)
	}
	if err := writeFile(path, "new", false); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(path)
	if string(got) != "new" {
		t.Fatalf("after truncate: %q", got)
	}
}

func TestRemoveFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := removeFile(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("file still present: %v", err)
	}
	if err := removeFile(path); err != nil {
		t.Fatalf("missing file must succeed like rm -f: %v", err)
	}
	sub := filepath.Join(dir, "d")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := removeFile(sub); err == nil {
		t.Fatal("directory: want error like rm -f")
	}
	if _, err := os.Stat(sub); err != nil {
		t.Fatalf("directory removed: %v", err)
	}
}
