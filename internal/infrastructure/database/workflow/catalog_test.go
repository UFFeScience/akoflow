package workflow

import (
	"context"
	"fmt"
	"testing"
)

func TestCatalogCountsAllRunsButReturnsThreeHeadersForLatestVersion(t *testing.T) {
	r := setupRepository(t)
	ctx := context.Background()
	for _, statement := range []string{
		`INSERT INTO workflow_definitions(id,external_id,name) VALUES ('w','w','Workflow'),('empty','empty','Empty')`,
		`INSERT INTO workflow_versions(id,workflow_id,version,definition_hash) VALUES ('v1','w',1,'1'),('v2','w',2,'2'),('v-empty','empty',1,'e')`,
		`INSERT INTO execution_scopes(id,name) VALUES ('scope','Scope')`,
		`INSERT INTO schedule_plans(id,workflow_version_id,execution_scope_id,source,algorithm) VALUES ('old','v1','scope','plugin','test'),('p','v2','scope','plugin','test'),('unused','v2','scope','plugin','test')`,
		`INSERT INTO execution_runs(id,schedule_plan_id,mode,status,cost,started_at) VALUES ('old-run','old','real','completed',99,'2099-01-01 00:00:00')`,
	} {
		if _, err := r.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 5; i++ {
		if _, err := r.db.Exec(`INSERT INTO execution_runs(id,schedule_plan_id,mode,status,cost,started_at) VALUES (?,'p','real',?,2,?)`,
			fmt.Sprintf("r%d", i), []string{"failed", "completed", "completed", "completed", "running"}[i], fmt.Sprintf("2026-01-01 00:00:0%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := r.ListCatalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].RunCount != 0 || len(entries[0].RecentRuns) != 0 {
		t.Fatalf("empty workflow: %+v", entries)
	}
	e := entries[1]
	if e.Version.ID != "v2" || e.PlanCount != 2 || e.RunCount != 5 || e.CompletedRunCount != 3 ||
		e.ObservedCost != 10 || len(e.RecentRuns) != 3 || e.RecentRuns[0].Run.ID != "r4" ||
		e.RecentRuns[2].Run.ID != "r2" || e.LatestExecutionAt != e.RecentRuns[0].Run.StartedAt.UnixMilli() {
		t.Fatalf("incorrect catalog summary: %+v", e)
	}
}

func TestCatalogDistinguishesLogicalActivitiesAndOccurrences(t *testing.T) {
	r := setupRepository(t)
	ctx := context.Background()
	for _, statement := range []string{
		`INSERT INTO workflow_definitions(id,external_id,name) VALUES ('w','w','Mixed'),('legacy','legacy','Legacy')`,
		`INSERT INTO workflow_versions(id,workflow_id,version,definition_hash) VALUES ('v1','w',1,'1'),('v2','w',2,'2'),('dag','legacy',1,'dag')`,
		`INSERT INTO activity_types(id,name) VALUES('t','task')`,
	} {
		if _, err := r.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	insert := func(version, id, meta string) {
		t.Helper()
		if _, err := r.db.Exec(`INSERT INTO activity_definitions
    (id,workflow_version_id,activity_type_id,external_id,name,kind,capabilities,command_spec,resource_requirements,policy,metadata)
    VALUES(?,?,'t',?,?,'task','[]','{}','{}','{}',?)`, id, version, id, id, meta); err != nil {
			t.Fatal(err)
		}
	}
	insert("v1", "old", `{}`)
	insert("dag", "single", `{"flowIteration":2}`)
	insert("v2", "start", `{}`)
	insert("v2", "end", `{"flowActivity":"end","flowIteration":0}`)
	for i := 1; i <= 10; i++ {
		insert("v2", fmt.Sprintf("work-%d", i), fmt.Sprintf(`{"flowActivity":"work","flowIteration":%d}`, i))
	}
	check := func(total, logical, repeated int) {
		t.Helper()
		rows, err := r.ListCatalog(ctx)
		if err != nil || len(rows) != 2 {
			t.Fatal(err, rows)
		}
		old, entry := rows[0], rows[1]
		if old.ActivityCount != 1 || old.LogicalActivityCount != 1 || old.RepeatedActivityCount != 0 {
			t.Fatal(old)
		}
		if entry.ActivityCount != total || entry.LogicalActivityCount != logical || entry.RepeatedActivityCount != repeated {
			t.Fatal(entry)
		}
	}
	check(12, 3, 1)
	for i := 1; i <= 3; i++ {
		insert("v2", fmt.Sprintf("other-%d", i), fmt.Sprintf(`{"flowActivity":"work","flowIteration":%d}`, i))
	}
	check(15, 4, 2)

	// An edited harness may start at occurrence 2 or contain a duplicate.
	insert("v2", "trial-2", `{"harnessTemplate":"trial","harnessOccurrence":2}`)
	check(16, 5, 2)
	insert("v2", "trial-3", `{"harnessTemplate":"trial","harnessOccurrence":3}`)
	check(17, 5, 3)
	insert("v2", "copy-2", `{"harnessTemplate":"trial","harnessOccurrence":2}`)
	check(18, 6, 3)
	insert("v2", "trial", `{"harnessTemplate":"trial","harnessOccurrence":1}`)
	check(19, 6, 3)
	insert("v2", "copy", `{"harnessTemplate":"trial","harnessOccurrence":1}`)
	check(20, 6, 4)
	insert("v2", "report", `{"harnessTemplate":"report","harnessOccurrence":3}`)
	insert("v2", "missing-template", `{"harnessOccurrence":2}`)
	insert("v2", "invalid", `{"harnessOccurrence":2`)
	insert("v2", "native", `{"flowActivity":"other","flowIteration":1,"harnessTemplate":"report","harnessOccurrence":1}`)
	check(24, 10, 4)
}
