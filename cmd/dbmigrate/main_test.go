package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunSkipsWhenDirectoryHasNoSQLMigrations(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "README.md"), []byte("No migrations yet.\n"), 0o600); err != nil {
		t.Fatalf("write migration directory note: %v", err)
	}

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	if err := run([]string{directory}, &stdout, &stderr); err != nil {
		t.Fatalf("run migration command: %v", err)
	}
	if !strings.Contains(stdout.String(), "No SQL migrations") {
		t.Errorf("stdout = %q, want no-migrations notice", stdout.String())
	}
	if got := stderr.String(); got != "" {
		t.Errorf("stderr = %q, want empty output", got)
	}
}

func TestHasSQLMigrationsIgnoresDirectoriesAndNonSQLFiles(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	if err := os.Mkdir(filepath.Join(directory, "nested.sql"), 0o700); err != nil {
		t.Fatalf("create nested directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(directory, "README.md"), []byte("note"), 0o600); err != nil {
		t.Fatalf("write note: %v", err)
	}

	hasMigrations, err := hasSQLMigrations(directory)
	if err != nil {
		t.Fatalf("inspect migration directory: %v", err)
	}
	if hasMigrations {
		t.Fatal("hasSQLMigrations() = true without a SQL migration file")
	}

	if err := os.WriteFile(filepath.Join(directory, "001_create_schema.sql"), []byte("-- +goose Up\n"), 0o600); err != nil {
		t.Fatalf("write SQL migration: %v", err)
	}

	hasMigrations, err = hasSQLMigrations(directory)
	if err != nil {
		t.Fatalf("inspect migration directory after adding SQL file: %v", err)
	}
	if !hasMigrations {
		t.Fatal("hasSQLMigrations() = false with a SQL migration file")
	}
}
