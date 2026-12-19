package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/UFFeScience/akoflow/internal/infrastructure/database/schema"
)

const beforeHarnessPresets = "b37b5c8f2a8b2da1b9089be8533945e3eee2c9bc04de59b77db12ef36eac2c99"
const beforeHarness = "59960332b9c201d40f310cd44ca46ae3c5b5b3d86cb34cd3cbd11dc1444732a8"
const beforeWebhookFields = "e72c110caa70c1fa15dda3d8e32b3deabc0e5ad4b8095a2a10b66c9f63a1b4b7"
const beforeExecutionGates = "6d803161e552bd72f9466143a40cd21c597a83638e8db991e14b3912a4c28be4"
const beforeExecutionSchedules = "92f25ba449c1f16fb3db785b382940f6dff2116f8aa28dcdc0479f4a85c64730"

func addExecutionSchedules(ctx context.Context, db *sql.DB) (bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var count int
	var checksum string
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*), COALESCE(MAX(checksum), '') FROM schema_metadata").Scan(&count, &checksum); err != nil {
		return false, nil
	}
	if count != 1 {
		return false, nil
	}
	marker, known := map[string]string{
		beforeExecutionSchedules: "-- Recurring execution schedules\n",
		beforeExecutionGates:     "-- Durable activity gates\n",
		beforeWebhookFields:      "-- Webhook fields\n",
		beforeHarness:            "-- Harness runs\n",
		beforeHarnessPresets:     "-- Harness presets\n",
	}[checksum]
	if !known {
		return false, nil
	}
	_, addition, found := strings.Cut(schema.SQL, marker)
	if !found {
		return false, fmt.Errorf("execution schema is missing")
	}
	if _, err := tx.ExecContext(ctx, addition); err != nil {
		return false, fmt.Errorf("add execution schema: %w", err)
	}
	for _, table := range requiredTables() {
		if err := requireTable(ctx, tx, table); err != nil {
			return false, err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE schema_metadata SET checksum=?, applied_at=?", schemaChecksum(), time.Now().UTC()); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
