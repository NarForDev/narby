package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func open(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestRunsSurviveReopenAndUnfinishedRunsBecomeCrashes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "narby.db")
	start := time.UnixMilli(1_700_000_000_000)

	s := open(t, path)
	if _, err := s.StartRun(10, "v1", start); err != nil { // never ended: simulates a crash
		t.Fatal(err)
	}
	if _, ok, err := s.LastCrash(); err != nil || ok {
		t.Fatalf("crash reported before restart: ok=%v err=%v", ok, err)
	}
	s.Close()

	s = open(t, path)
	id, err := s.StartRun(11, "v1", start.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	crash, ok, err := s.LastCrash()
	if err != nil || !ok || !crash.Equal(start) {
		t.Fatalf("crash not recorded: %v %v %v", crash, ok, err)
	}
	if err := s.EndRun(id, start.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s = open(t, path)
	if _, err := s.StartRun(12, "v1", start.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if crash, _, _ := s.LastCrash(); !crash.Equal(start) {
		t.Fatalf("cleanly ended run was marked crashed; last crash %v", crash)
	}
}

func TestCurrentSchemaIsNotBackedUpOrMigratedAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "narby.db")
	open(t, path).Close()
	open(t, path).Close()
	if _, err := os.Stat(path + ".bak"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("backup created without a pending migration: %v", err)
	}
}

func TestRejectsDatabaseFromNewerBuild(t *testing.T) {
	path := filepath.Join(t.TempDir(), "narby.db")
	s := open(t, path)
	if _, err := s.db.Exec(`PRAGMA user_version = 99`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(path); err == nil {
		t.Fatal("opened a database with a newer schema")
	}
}

func TestPendingMigrationBacksUpFirst(t *testing.T) {
	path := filepath.Join(t.TempDir(), "narby.db")
	open(t, path).Close()
	migrations = append(migrations, `CREATE TABLE extra (id INTEGER)`)
	defer func() { migrations = migrations[:len(migrations)-1] }()
	open(t, path).Close()
	if _, err := os.Stat(path + ".bak"); err != nil {
		t.Fatalf("no backup before migration: %v", err)
	}
}
