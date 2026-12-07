package hubpublish

import (
	"encoding/json"
	"maps"
	"sort"

	apirequests "github.com/UFFeScience/akoflow/internal/api/requests"
	"github.com/UFFeScience/akoflow/internal/domain"
	"gopkg.in/yaml.v3"
)

func timingDefinitionYAML(definition domain.WorkflowDefinition) ([]byte, error) {
	definition.Version.Activities = append([]domain.Activity(nil), definition.Version.Activities...)
	for index := range definition.Version.Activities {
		activity := &definition.Version.Activities[index]
		activity.Metadata = maps.Clone(activity.Metadata)
		delete(activity.Metadata, "fileRetention")
		delete(activity.Metadata, "workflowFileRetention")
	}
	request := apirequests.FromDomain(definition)
	sortWorkflowDefinition(&request)
	return request.YAML()
}

func sortWorkflowDefinition(request *apirequests.Workflow) {
	for _, activity := range request.Spec.Activities {
		sort.Strings(activity.DependsOn)
	}
	sort.Slice(request.Spec.Activities, func(i, j int) bool {
		return request.Spec.Activities[i].Name < request.Spec.Activities[j].Name
	})
	sort.Slice(request.Spec.DataDependencies, func(i, j int) bool {
		a, b := request.Spec.DataDependencies[i], request.Spec.DataDependencies[j]
		if a.ProducerActivity != b.ProducerActivity {
			return a.ProducerActivity < b.ProducerActivity
		}
		if a.ConsumerActivity != b.ConsumerActivity {
			return a.ConsumerActivity < b.ConsumerActivity
		}
		if a.LogicalName != b.LogicalName {
			return a.LogicalName < b.LogicalName
		}
		return a.SizeBytes < b.SizeBytes
	})
}

func sameTimingDefinition(original, edited, name string) bool {
	fingerprint := func(value string) string {
		definition, err := parseImportedWorkflow(value, name)
		if err != nil {
			return ""
		}
		document, err := timingDefinitionYAML(definition)
		if err != nil {
			return ""
		}
		return digest(document)
	}
	base := fingerprint(original)
	return base != "" && fingerprint(edited) == base
}

func parseImportedWorkflow(value, name string) (domain.WorkflowDefinition, error) {
	var input any
	if err := yaml.Unmarshal([]byte(value), &input); err != nil {
		return domain.WorkflowDefinition{}, err
	}
	body, err := json.Marshal(input)
	if err != nil {
		return domain.WorkflowDefinition{}, err
	}
	var request apirequests.Workflow
	if err := json.Unmarshal(body, &request); err != nil {
		return domain.WorkflowDefinition{}, err
	}
	request.Name = name
	return request.Domain()
}

func matchesReorderedImport(pinnedYAML string, executed domain.WorkflowDefinition, importedHash string) bool {
	pinned, err := parseImportedWorkflow(pinnedYAML, executed.Name)
	if err != nil {
		return false
	}
	pinnedHash, err := workflowChecksum(pinned, true)
	if err != nil || pinnedHash != importedHash {
		return false
	}
	pinnedDocument := apirequests.FromDomain(pinned)
	executedDocument := apirequests.FromDomain(executed)
	sortWorkflowDefinition(&pinnedDocument)
	sortWorkflowDefinition(&executedDocument)
	expected, err := executionWorkflowChecksum(pinnedDocument, true)
	if err != nil {
		return false
	}
	actual, err := executionWorkflowChecksum(executedDocument, true)
	return err == nil && actual == expected
}
