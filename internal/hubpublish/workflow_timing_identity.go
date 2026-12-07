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
		return a.LogicalName < b.LogicalName
	})
	return request.YAML()
}

func sameTimingDefinition(original, edited, name string) bool {
	fingerprint := func(value string) string {
		var input any
		if yaml.Unmarshal([]byte(value), &input) != nil {
			return ""
		}
		body, err := json.Marshal(input)
		if err != nil {
			return ""
		}
		var request apirequests.Workflow
		if json.Unmarshal(body, &request) != nil {
			return ""
		}
		request.Name = name
		definition, err := request.Domain()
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
