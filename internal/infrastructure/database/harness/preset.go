package harness

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/google/uuid"
)

const presetFields = "id,name,revision,created_ns,updated_ns,request_json"

type presetRow interface{ Scan(...any) error }

func readPreset(row presetRow) (harness.Preset, error) {
	var p harness.Preset
	var created, updated int64
	var encoded string
	if err := row.Scan(&p.ID, &p.Name, &p.Revision, &created, &updated, &encoded); err != nil {
		return p, err
	}
	p.CreatedAt, p.UpdatedAt = time.Unix(0, created).UTC(), time.Unix(0, updated).UTC()
	err := json.Unmarshal([]byte(encoded), &p.Request)
	return p, err
}

func (j Journal) ListPresets(ctx context.Context) ([]harness.Preset, error) {
	rows, err := j.DB.QueryContext(ctx, "SELECT "+presetFields+" FROM harness_presets ORDER BY name_key")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	presets := []harness.Preset{}
	for rows.Next() {
		p, err := readPreset(rows)
		if err != nil {
			return nil, err
		}
		presets = append(presets, p)
	}
	return presets, rows.Err()
}

func (j Journal) GetPreset(ctx context.Context, id string) (harness.Preset, error) {
	return readPreset(j.DB.QueryRowContext(ctx, "SELECT "+presetFields+" FROM harness_presets WHERE id=?", id))
}

func (j Journal) SavePreset(ctx context.Context, id string, input harness.PresetInput) (harness.Preset, error) {
	if err := input.Validate(id != ""); err != nil {
		return harness.Preset{}, err
	}
	raw, err := json.Marshal(input.Request)
	if err != nil {
		return harness.Preset{}, err
	}
	key := strings.ToLower(input.Name)
	now := time.Now().UTC().UnixNano()
	var row *sql.Row
	if id == "" {
		row = j.DB.QueryRowContext(ctx, `INSERT INTO harness_presets(id,name,name_key,revision,created_ns,updated_ns,request_json)
VALUES(?,?,?,1,?,?,?) ON CONFLICT(name_key) DO NOTHING RETURNING `+presetFields, uuid.NewString(), input.Name, key, now, now, string(raw))
	} else {
		// Compare and update in one statement so concurrent editors cannot
		// overwrite each other or replace an unrelated preset of the same name.
		row = j.DB.QueryRowContext(ctx, `UPDATE OR IGNORE harness_presets SET name=?, name_key=?, revision=revision+1, updated_ns=?,request_json=?
WHERE id=? AND revision=? RETURNING `+presetFields, input.Name, key, now, string(raw), id, input.Revision)
	}
	saved, err := readPreset(row)
	if errors.Is(err, sql.ErrNoRows) {
		return saved, harness.ErrPresetConflict
	}
	return saved, err
}

func (j Journal) DeletePreset(ctx context.Context, id string, revision int) error {
	result, err := j.DB.ExecContext(ctx, "DELETE FROM harness_presets WHERE id=? AND revision=?", id, revision)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return harness.ErrPresetConflict
	}
	return err
}
