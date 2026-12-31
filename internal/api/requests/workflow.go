package requests

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/UFFeScience/akoflow/internal/domain"
	domainexecution "github.com/UFFeScience/akoflow/internal/domain/execution"
	"github.com/UFFeScience/akoflow/internal/domain/workflow"
	"gopkg.in/yaml.v3"
)

type Workflow struct {
	revision int
	Name     string       `json:"name"`
	Spec     WorkflowSpec `json:"spec"`
}

// FromDomain converts a persisted workflow back to the portable authoring
// format accepted by Domain. It deliberately omits generated IDs and runtime
// resolution state, so an exported file can be imported as a new definition.
func FromDomain(definition domain.WorkflowDefinition) Workflow {
	if len(definition.Version.Activities) > 0 {
		meta := definition.Version.Activities[0].Metadata
		if source, ok := meta["bashFlowSource"].(string); ok {
			var original Workflow
			if json.Unmarshal([]byte(source), &original) == nil && original.Spec.Flow != nil {
				original.Name = definition.Name
				return original
			}
		}
	}
	dependencies := make(map[string][]string)
	for _, dependency := range definition.Version.Dependencies {
		dependencies[dependency.ActivityID] = append(dependencies[dependency.ActivityID], dependency.DependsOnActivityID)
	}
	activityNames := make(map[string]string, len(definition.Version.Activities))
	for _, activity := range definition.Version.Activities {
		activityNames[activity.ID] = activity.Name
	}
	request := Workflow{Name: definition.Name, Spec: WorkflowSpec{Namespace: definition.Namespace}}
	for _, activity := range definition.Version.Activities {
		command := activity.Command
		command.ResolvedExecutable = nil
		predecessors := make([]string, 0, len(dependencies[activity.ID]))
		for _, predecessorID := range dependencies[activity.ID] {
			if name := activityNames[predecessorID]; name != "" {
				predecessors = append(predecessors, name)
			}
		}
		metadata := activity.Metadata
		item := WorkflowActivity{
			Name: activity.Name, Command: command,
			CPULimit:    strconv.FormatFloat(activity.Resources.CPU, 'f', -1, 64),
			MemoryLimit: strconv.FormatInt(activity.Resources.MemoryBytes, 10),
			DependsOn:   predecessors,
			Simulation:  activity.Simulation,
		}
		if activity.ActivityTypeID != versionPrefix(definition)+"-activity" {
			item.ActivityType = strings.TrimPrefix(activity.ActivityTypeID, versionPrefix(definition)+"-")
		}
		item.Metadata = map[string]any{}
		for key, value := range metadata {
			item.Metadata[key] = value
		}
		if templates, ok := item.Metadata["scheduleTemplates"]; ok {
			data, _ := json.Marshal(templates)
			var values []scheduleTemplate
			if json.Unmarshal(data, &values) == nil {
				for _, v := range values {
					request.Spec.Triggers = append(request.Spec.Triggers, v.Trigger)
				}
			}
			delete(item.Metadata, "scheduleTemplates")
		}
		delete(item.Metadata, "workspaceProjectionVolumes") // derived for each placement
		if metadata != nil {
			item.Runtime, _ = metadata["runtime"].(string)
			item.ResourceSelector, _ = metadata["resourceSelector"].(string)
			item.KeepDisk, _ = metadata["keepDisk"].(bool)
			item.MountPath, _ = metadata["mountPath"].(string)
			item.WorkspaceSeedPath, _ = metadata["workspaceSeedPath"].(string)
		}
		restoreSettings(&item)
		request.Spec.Activities = append(request.Spec.Activities, item)
	}
	for _, dependency := range definition.Version.DataDependencies {
		request.Spec.DataDependencies = append(request.Spec.DataDependencies, WorkflowDataDependency{
			ProducerActivity: activityNames[dependency.ProducerActivityID],
			ConsumerActivity: activityNames[dependency.ConsumerActivityID],
			LogicalName:      dependency.LogicalName,
			SizeBytes:        dependency.SizeBytes,
		})
	}
	return request
}

// PortableWorkflow retains the authored default used to label workflow artifacts.
// FromDomain also serves existing stored checksums, whose document must stay stable.
func PortableWorkflow(definition domain.WorkflowDefinition) Workflow {
	request := FromDomain(definition)
	if request.Spec.Flow == nil {
		for i := range request.Spec.Activities {
			item := &request.Spec.Activities[i]
			// The domain stores output paths in metadata. Domain() reads the
			// authored field when a copy or a new version is saved.
			switch outputs := item.Metadata["expectedOutputs"].(type) {
			case []string:
				item.ExpectedOutputs = append([]string(nil), outputs...)
			case []any:
				for _, entry := range outputs {
					if path, ok := entry.(string); ok {
						item.ExpectedOutputs = append(item.ExpectedOutputs, path)
					}
				}
			}
		}
	}
	for _, activityType := range definition.Types {
		if activityType.ID == versionPrefix(definition)+"-activity" {
			request.Spec.Image = activityType.DefaultImage
			break
		}
	}
	return request
}

// YAML serializes through JSON keys first, which keeps the portable document
// stable even for nested domain types that only declare json tags.
func (request Workflow) YAML() ([]byte, error) {
	encoded, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	var document any
	if err := json.Unmarshal(encoded, &document); err != nil {
		return nil, err
	}
	return yaml.Marshal(document)
}

type WorkflowSpec struct {
	Flow             *Flow                    `json:"flow,omitempty"`
	Triggers         []Trigger                `json:"triggers,omitempty"`
	Namespace        string                   `json:"namespace"`
	Image            string                   `json:"image,omitempty"`
	StorageClassName string                   `json:"storageClassName,omitempty"`
	StorageSize      string                   `json:"storageSize,omitempty"`
	StoragePolicy    StoragePolicy            `json:"storagePolicy,omitempty"`
	MountPath        string                   `json:"mountPath,omitempty"`
	Activities       []WorkflowActivity       `json:"activities"`
	DataDependencies []WorkflowDataDependency `json:"dataDependencies,omitempty"`
}

type WorkflowDataDependency struct {
	ProducerActivity string `json:"producerActivity"`
	ConsumerActivity string `json:"consumerActivity"`
	LogicalName      string `json:"logicalName"`
	SizeBytes        int64  `json:"sizeBytes"`
}

type StoragePolicy struct {
	Type string `json:"type,omitempty"`
}

type WorkflowActivity struct {
	orderOnly         []string
	authoredScript    *string
	settings          string
	Execution         *ExecutionSettings         `json:"execution,omitempty"`
	Cache             *CacheSettings             `json:"cache,omitempty"`
	Recovery          *RecoverySettings          `json:"recovery,omitempty"`
	Inputs            map[string]FlowFile        `json:"inputs,omitempty"`
	Outputs           map[string]FlowFile        `json:"outputs,omitempty"`
	Name              string                     `json:"name"`
	ActivityType      string                     `json:"activityType,omitempty"`
	Metadata          map[string]any             `json:"metadata,omitempty"`
	Command           domain.ActivityCommand     `json:"command,omitzero"`
	Image             string                     `json:"image,omitempty"`
	Runtime           string                     `json:"runtime,omitempty"`
	Run               string                     `json:"run,omitempty"`
	MemoryLimit       string                     `json:"memoryLimit,omitempty"`
	CPULimit          string                     `json:"cpuLimit,omitempty"`
	DependsOn         []string                   `json:"dependsOn,omitempty"`
	ResourceSelector  string                     `json:"resourceSelector,omitempty"`
	KeepDisk          bool                       `json:"keepDisk,omitempty"`
	MountPath         string                     `json:"mountPath,omitempty"`
	WorkspaceSeedPath string                     `json:"workspaceSeedPath,omitempty"`
	ExpectedOutputs   []string                   `json:"expectedOutputs,omitempty"`
	Simulation        *domain.ActivitySimulation `json:"simulation,omitempty"`
}

func (request Workflow) Domain() (domain.WorkflowDefinition, error) {
	for _, a := range request.Spec.Activities {
		if _, ok := a.Metadata["flowGuards"]; ok {
			return domain.WorkflowDefinition{}, fmt.Errorf("reserved flow guards")
		}
		if _, ok := a.Metadata["bashFlowSource"]; ok {
			return domain.WorkflowDefinition{}, fmt.Errorf("reserved flow metadata")
		}
		if _, ok := a.Metadata["scheduleTemplates"]; ok {
			return domain.WorkflowDefinition{}, fmt.Errorf("reserved schedule metadata")
		}
		if request.Spec.Flow == nil && (len(a.Inputs) > 0 || len(a.Outputs) > 0) {
			return domain.WorkflowDefinition{}, fmt.Errorf("file bindings require flow")
		}
	}
	templates, err := scheduleTemplates(request.Spec.Triggers)
	if err != nil {
		return domain.WorkflowDefinition{}, err
	}
	var source []byte
	if request.Spec.Flow != nil {
		source, err = json.Marshal(request)
		if err != nil {
			return domain.WorkflowDefinition{}, err
		}
	}
	request.Spec, err = applyPolicies(request.Spec)
	if err != nil {
		return domain.WorkflowDefinition{}, err
	}
	if request.Spec.Flow != nil {
		compiled, err := planFlow(request.Spec)
		if err != nil {
			return domain.WorkflowDefinition{}, err
		}
		request.Spec.Activities = compiled
	}
	return request.buildDefinition(source, templates)
}
func (request Workflow) buildDefinition(source []byte, templates []scheduleTemplate) (domain.WorkflowDefinition, error) {
	workflowID := identifier(request.Name)
	if workflowID == "" || request.Spec.Namespace == "" {
		return domain.WorkflowDefinition{}, fmt.Errorf("workflow name and spec.namespace are required")
	}
	number, versionID, prefix := request.versionIdentity(workflowID)
	typeID := prefix + "-activity"
	definition := domain.WorkflowDefinition{
		ID: workflowID, ExternalID: workflowID, Name: request.Name, Namespace: request.Spec.Namespace,
		Types:   []domain.ActivityType{{ID: typeID, Name: request.Name + " activity", DefaultImage: request.Spec.Image}},
		Version: domain.WorkflowVersion{ID: versionID, WorkflowID: workflowID, Version: number, DefinitionHash: versionID},
	}
	names := make(map[string]string, len(request.Spec.Activities))
	for _, value := range request.Spec.Activities {
		id := identifier(value.Name)
		if id == "" {
			return domain.WorkflowDefinition{}, fmt.Errorf("activity name is required")
		}
		if _, exists := names[value.Name]; exists {
			return domain.WorkflowDefinition{}, fmt.Errorf("duplicate activity %q", value.Name)
		}
		names[value.Name] = prefix + "-" + id
	}
	for index, value := range request.Spec.Activities {
		activityTypeID := typeID
		if value.ActivityType != "" {
			family := identifier(value.ActivityType)
			if family == "" {
				return domain.WorkflowDefinition{}, fmt.Errorf("activity %q has an empty activityType", value.Name)
			}
			activityTypeID = prefix + "-" + family
			found := false
			for _, existing := range definition.Types {
				if existing.ID == activityTypeID {
					found = true
					break
				}
			}
			if !found {
				definition.Types = append(definition.Types, domain.ActivityType{ID: activityTypeID, Name: value.ActivityType, DefaultImage: request.Spec.Image})
			}
		}
		activity, err := activityDomain(value, names[value.Name], request.Spec.Image, versionID, activityTypeID, index)
		if err != nil {
			return domain.WorkflowDefinition{}, err
		}
		if index == 0 {
			attachFlowMetadata(activity, source, templates)
		}
		definition.Version.Activities = append(definition.Version.Activities, activity)
		for _, predecessor := range value.DependsOn {
			predecessorID, exists := names[predecessor]
			if !exists {
				return domain.WorkflowDefinition{}, fmt.Errorf("activity %q depends on unknown activity %q", value.Name, predecessor)
			}
			edge := value.precedence(activity.ID, predecessor, predecessorID)
			definition.Version.Dependencies = append(definition.Version.Dependencies, edge)
		}
	}
	for _, value := range request.Spec.DataDependencies {
		producerID, producerExists := names[value.ProducerActivity]
		consumerID, consumerExists := names[value.ConsumerActivity]
		if !producerExists || !consumerExists {
			return domain.WorkflowDefinition{}, fmt.Errorf("data dependency %q references an unknown activity", value.LogicalName)
		}
		if value.LogicalName == "" || value.SizeBytes <= 0 {
			return domain.WorkflowDefinition{}, fmt.Errorf("data dependency between %q and %q requires logicalName and positive sizeBytes", value.ProducerActivity, value.ConsumerActivity)
		}
		definition.Version.DataDependencies = append(definition.Version.DataDependencies, domain.ActivityDataDependency{
			ProducerActivityID: producerID, ConsumerActivityID: consumerID,
			LogicalName: value.LogicalName, SizeBytes: value.SizeBytes,
		})
	}
	return definition, nil
}

func (a WorkflowActivity) precedence(id, parent, parentID string) domain.ActivityDependency {
	edge := domain.ActivityDependency{ActivityID: id, DependsOnActivityID: parentID, Type: "control"}
	if slices.Contains(a.orderOnly, parent) {
		edge.Type = workflow.OrderOnly
	}
	return edge
}

func activityDomain(value WorkflowActivity, activityID, defaultImage, versionID, typeID string, index int) (domain.Activity, error) {
	if err := domainexecution.ValidateFileRetentionMetadata(value.Metadata); err != nil {
		return domain.Activity{}, fmt.Errorf("activity %q: %w", value.Name, err)
	}
	cpu, err := cpuValue(value.CPULimit)
	if err != nil {
		return domain.Activity{}, fmt.Errorf("activity %q cpuLimit: %w", value.Name, err)
	}
	memory, err := byteValue(value.MemoryLimit)
	if err != nil {
		return domain.Activity{}, fmt.Errorf("activity %q memoryLimit: %w", value.Name, err)
	}
	command := value.Command
	if command.Entrypoint == "" && value.Run != "" {
		command.Entrypoint = "sh"
		command.Arguments = []string{"-c", value.Run}
	}
	simulationActivity := value.Simulation != nil
	if command.Executable == nil {
		image := value.Image
		if image == "" {
			image = defaultImage
		}
		if image != "" {
			command.Executable = &domain.ExecutableReference{
				Source:   domain.ExecutableSource{Type: domain.ExecutableSourceOCI, Reference: image},
				Delivery: domain.ExecutableDelivery{Strategy: domain.DeliveryAuto},
			}
		}
	}
	if !simulationActivity && (command.Entrypoint == "" || command.Executable == nil) {
		return domain.Activity{}, fmt.Errorf("activity %q command.entrypoint and command.executable are required", value.Name)
	}
	if command.Executable != nil {
		if err := command.Executable.Validate(); err != nil {
			return domain.Activity{}, fmt.Errorf("activity %q: %w", value.Name, err)
		}
	}
	capabilities := make([]domain.ActivityCapability, 0, 2)
	if command.Entrypoint != "" && command.Executable != nil {
		capabilities = append(capabilities, domain.ActivityCapabilityReal)
	}
	if simulationActivity {
		capabilities = append(capabilities, domain.ActivityCapabilitySimulation)
	}
	metadata := map[string]any{}
	for key, value := range value.Metadata {
		metadata[key] = value
	}
	if value.settings != "" {
		metadata["activitySettings"] = value.settings
	}
	delete(metadata, "workspaceProjectionVolumes") // executor recomputes from assignment
	metadata["runtime"], metadata["resourceSelector"] = value.Runtime, value.ResourceSelector
	metadata["keepDisk"], metadata["mountPath"] = value.KeepDisk, value.MountPath
	metadata["workspaceSeedPath"], metadata["expectedOutputs"] = value.WorkspaceSeedPath, value.ExpectedOutputs
	return domain.Activity{
		ID: activityID, WorkflowVersionID: versionID, ActivityTypeID: typeID,
		ExternalID: identifier(value.Name), Name: value.Name, Kind: domain.ActivityKindTask,
		Capabilities: capabilities,
		Command:      command,
		Resources:    domain.ActivityResources{CPU: cpu, MemoryBytes: memory},
		Simulation:   value.Simulation,
		Policy:       domain.ActivityPolicy{TimeoutSeconds: 3600, MaxAttempts: 1}, Priority: len(value.DependsOn) + index,
		Metadata: metadata,
	}, nil
}

func identifier(value string) string { return workflow.Identifier(value) }

func cpuValue(value string) (float64, error) {
	if value == "" {
		return 0.1, nil
	}
	if strings.HasSuffix(value, "m") {
		milli, err := strconv.ParseFloat(strings.TrimSuffix(value, "m"), 64)
		return milli / 1000, err
	}
	return strconv.ParseFloat(value, 64)
}

func byteValue(value string) (int64, error) {
	if value == "" {
		return 16 * 1024 * 1024, nil
	}
	multipliers := map[string]float64{"Ki": 1024, "Mi": 1024 * 1024, "Gi": 1024 * 1024 * 1024}
	for suffix, multiplier := range multipliers {
		if strings.HasSuffix(value, suffix) {
			number, err := strconv.ParseFloat(strings.TrimSuffix(value, suffix), 64)
			return int64(number * multiplier), err
		}
	}
	return strconv.ParseInt(value, 10, 64)
}

func attachFlowMetadata(activity domain.Activity, source []byte, templates []scheduleTemplate) {

	if source != nil {
		activity.Metadata["bashFlowSource"] = string(source)
	}
	if len(templates) > 0 {
		activity.Metadata["scheduleTemplates"] = templates
	}
}

func restoreSettings(item *WorkflowActivity) {
	executable := item.Command.Executable
	if settings, ok := item.Metadata["activitySettings"].(string); ok {
		var authored WorkflowActivity
		if json.Unmarshal([]byte(settings), &authored) == nil {
			item.Execution, item.Cache, item.Recovery = authored.Execution, authored.Cache, authored.Recovery
			item.Command, item.Run = authored.Command, authored.Run
			item.Command.Executable = executable
			delete(item.Metadata, "activitySettings")
		}
	}
}

func versionPrefix(d domain.WorkflowDefinition) string {
	if d.Version.Version > 1 && len(d.Version.Activities) > 0 && strings.HasPrefix(d.Version.Activities[0].ActivityTypeID, d.Version.ID+"-") {
		return d.Version.ID
	}
	return d.ID
}

func (request Workflow) NextVersion(current domain.WorkflowDefinition) (domain.WorkflowDefinition, error) {
	if request.Name != current.Name || request.Spec.Namespace != current.Namespace || identifier(request.Name) != current.ID {
		return domain.WorkflowDefinition{}, fmt.Errorf("use duplicate to change workflow identity")
	}
	if len(request.Spec.Activities) == 0 {
		return domain.WorkflowDefinition{}, fmt.Errorf("at least one activity is required")
	}
	request.revision = current.Version.Version + 1
	return request.Domain()
}

func (request Workflow) versionIdentity(workflowID string) (int, string, string) {
	number := max(1, request.revision)
	versionID := fmt.Sprintf("%s-v%d", workflowID, number)
	prefix := workflowID
	if number > 1 {
		prefix = versionID
	}
	return number, versionID, prefix
}
