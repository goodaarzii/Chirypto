package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: dbmigrate <migration-directory>")
	}

	directory := args[0]
	hasMigrations, err := hasSQLMigrations(directory)
	if err != nil {
		return fmt.Errorf("inspect migration directory %q: %w", directory, err)
	}
	if !hasMigrations {
		fmt.Fprintf(stdout, "No SQL migrations in %s; skipping.\n", directory)
		return nil
	}

	command := exec.Command(
		"go",
		"run",
		"github.com/pressly/goose/v3/cmd/goose@v3.28.0",
		"-dir",
		directory,
		"up",
	)
	command.Stdout = stdout
	command.Stderr = stderr
	command.Env = os.Environ()
	if err := command.Run(); err != nil {
		return fmt.Errorf("apply Goose migrations in %q: %w", directory, err)
	}

	return nil
}

func hasSQLMigrations(directory string) (bool, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return false, err
	}

	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".sql") {
			return true, nil
		}
	}

	return false, nil
}
