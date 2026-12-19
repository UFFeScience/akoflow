package main

import (
	"strings"
	"testing"

	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/stretchr/testify/require"
)

func TestHarnessPresetsValidateWithoutStartingWork(t *testing.T) {
	api := newHarnessTestAPI(t, t.TempDir(), "")
	const path = "harness-presets/"
	req := harnessDemo()
	req.Mode, req.EnvironmentID = "compose", ""
	req.Context = "Use the same samples for each trial."
	req.ReviewSteps = true
	data := harness.PresetInput{Name: "  Experiment  ", Request: req}
	api.call(t, "POST", path, map[string]any{"name": "bad", "request": map[string]any{"apiKey": "never-store"}}, 400, nil)
	for _, change := range []func(*harness.PresetInput){
		func(p *harness.PresetInput) { p.Name = " \t" },
		func(p *harness.PresetInput) { p.Name = "A\nB" },
		func(p *harness.PresetInput) { p.Name = strings.Repeat("ô", 81) },
		func(p *harness.PresetInput) { p.Request.Context = strings.Repeat("ê", 2049) },
		func(p *harness.PresetInput) { p.Request.MaxSteps = 0 },
		func(p *harness.PresetInput) { p.Request.Activities = []string{"compare"} },
		func(p *harness.PresetInput) { p.Request.EnvironmentID = "missing" },
		func(p *harness.PresetInput) { p.Request.CatalogVersion = "stale" },
		func(p *harness.PresetInput) { p.Revision = 1 },
	} {
		invalid := data
		change(&invalid)
		api.call(t, "POST", path, invalid, 422, nil)
	}
	var p harness.Preset
	api.call(t, "POST", path, data, 201, &p)
	require.Equal(t, "Experiment", p.Name)
	require.Equal(t, 1, p.Request.MaxPerTemplate)
	require.Equal(t, req.Context, p.Request.Context)
	require.True(t, p.Request.ReviewSteps)
	require.Equal(t, 1, p.Revision)
	data.Name = "EXPERIMENT"
	api.call(t, "POST", path, data, 409, nil)
	var index struct {
		Presets []harness.Preset
		Runs    []harness.Run
	}
	api.call(t, "GET", "harnesses/", nil, 200, &index)
	require.Equal(t, []harness.Preset{p}, index.Presets)
	require.Empty(t, index.Runs)
}

func TestHarnessPresetsSurviveRestartAndCheckRevision(t *testing.T) {
	root := t.TempDir()
	const path = "harness-presets/"
	data := harness.PresetInput{Name: "Experiment", Request: harnessDemo()}
	data.Request.Mode, data.Request.EnvironmentID = "compose", ""
	data.Request.Provider, data.Request.Model = "openrouter", "model-id"
	var before harness.Preset
	t.Run("save offline", func(t *testing.T) {
		api := newHarnessTestAPI(t, root, "")
		api.call(t, "POST", path, data, 201, &before)
		api.call(t, "POST", "harnesses/", before.Request, 422, nil)
	})
	t.Run("revise and remove", func(t *testing.T) {
		api := newHarnessTestAPI(t, root, "")
		item := path + before.ID + "/"
		var after harness.Preset
		api.call(t, "GET", item, nil, 200, &after)
		require.Equal(t, before, after)
		api.call(t, "PUT", item, data, 422, nil)
		data.Revision = before.Revision
		data.Name = "Updated"
		data.Request.Context = "New criteria"
		api.call(t, "PUT", item, data, 200, &after)
		require.Equal(t, before.ID, after.ID)
		require.Equal(t, before.CreatedAt, after.CreatedAt)
		require.Equal(t, "New criteria", after.Request.Context)
		require.Equal(t, 2, after.Revision)
		api.call(t, "PUT", item, data, 409, nil)
		api.call(t, "DELETE", item, nil, 422, nil)
		api.call(t, "DELETE", item+"?revision=1", nil, 409, nil)
		api.call(t, "GET", item, nil, 200, nil)
		api.call(t, "DELETE", item+"?revision=2", nil, 200, nil)
		api.call(t, "GET", item, nil, 404, nil)
	})
}
