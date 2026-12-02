package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestMigrateAndSettings(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	applied, err := s.Migrate(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) == 0 {
		t.Fatal("expected migrations to be applied")
	}
	// Idempotent second run.
	again, err := s.Migrate(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 0 {
		t.Fatalf("migrations re-applied: %v", again)
	}
	var mode string
	if err := s.DB.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" {
		t.Fatalf("expected WAL journal mode, got %q", mode)
	}
	var fk int
	if err := s.DB.QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil {
		t.Fatal(err)
	}
	if fk != 1 {
		t.Fatal("foreign keys are not enabled")
	}
	if err := s.SetSetting(context.Background(), "test", "value"); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetSetting(context.Background(), "test", "")
	if err != nil || got != "value" {
		t.Fatalf("setting roundtrip failed: %q %v", got, err)
	}
	// Snapshot must be a standalone database.
	snapDir := t.TempDir()
	dest := filepath.Join(snapDir, "database.sqlite")
	if err := s.VacuumInto(context.Background(), dest); err != nil {
		t.Fatal(err)
	}
	snapshot, err := Open(snapDir)
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()
	var n int
	if err := snapshot.DB.QueryRow("SELECT COUNT(1) FROM schema_migrations").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("snapshot has no schema")
	}
}
