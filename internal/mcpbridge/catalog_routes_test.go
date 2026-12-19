package mcpbridge

import (
	"net/http"
	"slices"
	"testing"
)

func TestCatalogDescribesDelegatedRequestInputs(t *testing.T) {
	operations := map[string]Operation{}
	for _, op := range Catalog() {
		operations[op.Name] = op
	}
	for name, filters := range map[string][]string{
		"list_audit_events":     {"actorId", "executionId", "limit"},
		"audit_summary":         {"from", "to"},
		"audit_facets":          {"field", "category"},
		"get_execution":         {"view", "activityId", "page", "pageSize"},
		"list_cloud_operations": {"environmentId", "status", "pageSize"},
		"list_environments":     {"executionScopeId", "versionId"},
		"search_docker_hub":     {"page", "q"},
		"docker_hub_tags":       {"repository", "page"},
	} {
		for _, filter := range filters {
			if !slices.Contains(operations[name].Query, filter) {
				t.Errorf("%s omitted filter %s", name, filter)
			}
		}
	}
	if len(operations["get_execution_status"].Query) != 0 {
		t.Error("the status-only route should not advertise other execution views")
	}
	for name, fields := range map[string][]string{
		"hub_import_workflow":        {"uri", "name", "yaml", "reference", "expectedHash"},
		"hub_get_activity_estimates": {"uri", "activities"},
	} {
		properties, _ := operations[name].Body["properties"].(map[string]any)
		for _, field := range fields {
			if properties[field] == nil {
				t.Errorf("%s omitted request body field %s", name, field)
			}
		}
	}
}

func TestAdvertisedRoutesHonorEachClientProfile(t *testing.T) {
	operations := Catalog()
	for _, profile := range []Permission{Read, Write, Admin} {
		t.Run(string(profile), func(t *testing.T) {
			session := testSession(t, testBridge(t, profile, http.NotFound))
			advertised := map[string]bool{}
			for tool, err := range session.Tools(t.Context(), nil) {
				if err != nil {
					t.Fatal(err)
				}
				advertised[tool.Name] = tool.Annotations != nil && tool.Annotations.ReadOnlyHint
			}
			for _, op := range operations {
				readOnly, present := advertised[op.Name]
				required := op.Permission()
				allowed := profile == Admin || required == Read || profile == Write && required == Write
				if present != allowed {
					t.Errorf("unexpected visibility of %s (%s) for %s", op.Name, required, profile)
				}
				if present && readOnly != (required == Read) {
					t.Errorf("incorrect read-only hint for %s", op.Name)
				}
			}
		})
	}
}
