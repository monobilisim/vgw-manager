package services

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCheckBucketDirEmpty(t *testing.T) {
	dir := t.TempDir()
	if err := checkBucketDirEmpty(listDir, dir); err != nil {
		t.Fatalf("empty dir: %v", err)
	}

	if err := os.Mkdir(filepath.Join(dir, metaTmpDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkBucketDirEmpty(listDir, dir); err != nil {
		t.Fatalf("dir with only %s: %v", metaTmpDir, err)
	}

	if err := os.WriteFile(filepath.Join(dir, ".hidden"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := checkBucketDirEmpty(listDir, dir); !errors.Is(err, ErrBucketNotEmpty) {
		t.Fatalf("dir with object: %v, want ErrBucketNotEmpty", err)
	}

	if err := checkBucketDirEmpty(listDir, filepath.Join(dir, "missing")); err == nil || errors.Is(err, ErrBucketNotEmpty) {
		t.Fatalf("missing dir: %v, want a non-nil inspection error", err)
	}
}

func TestChecksumFor(t *testing.T) {
	const sum = "4f0a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8"
	list := []byte(sum + "  vgw-manager_1.2.0_linux_amd64.tar.gz\n" +
		"0000000000000000000000000000000000000000000000000000000000000000  vgw-manager_1.2.0_linux_arm64.tar.gz\n" +
		"abc  short.tar.gz\n")

	got, err := checksumFor(list, "vgw-manager_1.2.0_linux_amd64.tar.gz")
	if err != nil || got != sum {
		t.Fatalf("checksumFor = %q, %v; want %q", got, err, sum)
	}
	if _, err := checksumFor(list, "vgw-manager_1.2.0_darwin_amd64.tar.gz"); err == nil {
		t.Fatal("missing asset: want error")
	}
	if _, err := checksumFor(list, "short.tar.gz"); err == nil {
		t.Fatal("malformed sum: want error")
	}
}
