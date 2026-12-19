package database

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/UFFeScience/akoflow/internal/infrastructure/database/schema"
)

func TestRecurringMigrationPreservesExistingData(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir() + "/previous.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	previous, _, ok := strings.Cut(schema.SQL, "\n-- Recurring execution schedules\n")
	if !ok || fmt.Sprintf("%x", sha256.Sum256([]byte(previous))) != beforeExecutionSchedules {
		t.Fatal("previous schema no longer matches migration baseline")
	}
	if _, err := db.ExecContext(ctx, previous); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO schema_metadata(checksum,applied_at) VALUES(?,CURRENT_TIMESTAMP)", beforeExecutionSchedules); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO environments(id,name) VALUES('existing','Existing environment')"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Bootstrap(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	var name string
	if err := db.QueryRowContext(ctx, "SELECT name FROM environments WHERE id='existing'").Scan(&name); err != nil || name != "Existing environment" {
		t.Fatalf("existing data was not preserved: %q, %v", name, err)
	}
	if err := Validate(ctx, db); err != nil {
		t.Fatal(err)
	}
}

func TestGateMigrationPreservesSchedules(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir() + "/schedules.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	previous, _, ok := strings.Cut(schema.SQL, "\n-- Durable activity gates\n")
	if !ok || fmt.Sprintf("%x", sha256.Sum256([]byte(previous))) != beforeExecutionGates {
		t.Fatal("unexpected migration baseline")
	}
	if _, err = db.ExecContext(ctx, previous); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "INSERT INTO schema_metadata(checksum,applied_at) VALUES(?,CURRENT_TIMESTAMP)", beforeExecutionGates); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = Bootstrap(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	if err = Validate(ctx, db); err != nil {
		t.Fatal(err)
	}
}

func TestWebhookMigrationPreservesGateDeadline(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir() + "/gate.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	previous, _, ok := strings.Cut(schema.SQL, "\n-- Webhook fields\n")
	if !ok || fmt.Sprintf("%x", sha256.Sum256([]byte(previous))) != beforeWebhookFields {
		t.Fatal("unexpected migration baseline")
	}
	if _, err = db.ExecContext(ctx, previous); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "INSERT INTO schema_metadata(checksum,applied_at) VALUES(?,CURRENT_TIMESTAMP)", beforeWebhookFields); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "PRAGMA foreign_keys=OFF; INSERT INTO execution_gates VALUES('run','activity','approval',1234,123);"); err != nil {
		t.Fatal(err)
	}
	if err = Bootstrap(ctx, db); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = db.QueryRow("SELECT COUNT(*) FROM execution_gates WHERE deadline_ns=1234 AND released_ns=123 AND fields_json='{}' AND payload_json IS NULL").Scan(&n); err != nil || n != 1 {
		t.Fatal("existing release was lost", err)
	}
}

func TestHarnessMigrationKeepsPreviousSchema(t *testing.T) {
	ctx := t.Context()
	previous, _, ok := strings.Cut(schema.SQL, "\n-- Harness runs\n")
	if !ok || fmt.Sprintf("%x", sha256.Sum256([]byte(previous))) != beforeHarness {
		t.Fatal("missing prior schema")
	}
	db, err := Open(t.TempDir() + "/before-harness.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(previous); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO schema_metadata(checksum,applied_at) VALUES(?,CURRENT_TIMESTAMP)", beforeHarness); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO environments(id,name) VALUES('local','Existing')"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = Bootstrap(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err = db.QueryRow("SELECT COUNT(*) FROM environments WHERE id='local'").Scan(&count); err != nil || count != 1 {
		t.Fatal("catalog not preserved", err)
	}
	if err = db.QueryRow("SELECT COUNT(*) FROM harness_runs").Scan(&count); err != nil || count != 0 {
		t.Fatal("expected an empty run journal", err)
	}
}

func TestHarnessPresetMigrationPreservesHistory(t *testing.T) {
	ctx := t.Context()
	previous, _, ok := strings.Cut(schema.SQL, "\n-- Harness presets\n")
	if !ok || fmt.Sprintf("%x", sha256.Sum256([]byte(previous))) != beforeHarnessPresets {
		t.Fatal("unexpected preset migration baseline")
	}
	db, err := Open(t.TempDir() + "/before-presets.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(previous); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO schema_metadata(checksum,applied_at) VALUES(?,CURRENT_TIMESTAMP)", beforeHarnessPresets); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO harness_runs(id,status,updated_ns,document) VALUES('experiment','completed',1,'{}')"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = Bootstrap(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	var runs, presets int
	if err = db.QueryRow("SELECT (SELECT COUNT(*) FROM harness_runs WHERE id='experiment'),(SELECT COUNT(*) FROM harness_presets)").Scan(&runs, &presets); err != nil || runs != 1 || presets != 0 {
		t.Fatalf("unexpected history or presets after migration: %d %d %v", runs, presets, err)
	}
}
