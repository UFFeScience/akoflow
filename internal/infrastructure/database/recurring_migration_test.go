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
