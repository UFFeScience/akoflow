package workflow_engine_api_handler

import (
	"encoding/json"

	"github.com/UFFeScience/akoflow/internal/api/requests"
	"github.com/UFFeScience/akoflow/internal/application/harness"
	"github.com/google/go-containerregistry/pkg/name"
)

type harnessToolPreset struct {
	Title    string `json:"title"`
	Activity struct {
		Name        string `json:"name"`
		Image       string `json:"image"`
		CPULimit    string `json:"cpuLimit"`
		MemoryLimit string `json:"memoryLimit"`
	} `json:"activity"`
}

var harnessToolCatalog = loadHarnessToolCatalog()

func loadHarnessToolCatalog() []harnessToolPreset {
	var presets []harnessToolPreset
	if err := json.Unmarshal(activityPresets, &presets); err != nil {
		return nil
	}
	for i := range presets {
		presets[i].Activity.Image = harnessImageKey(presets[i].Activity.Image)
	}
	return presets
}

func harnessImageKey(image string) string {
	ref, err := name.ParseReference(image)
	if err != nil {
		return ""
	}
	return ref.Name()
}

func harnessTools(containers []string) []harness.Tool {
	grants := make(map[string]string, len(containers))
	for _, image := range containers {
		if key := harnessImageKey(image); key != "" && grants[key] == "" {
			grants[key] = image
		}
	}
	var tools []harness.Tool
	for _, preset := range harnessToolCatalog {
		if image, ok := grants[preset.Activity.Image]; ok {
			tools = append(tools, harness.Tool{Name: preset.Activity.Name, Image: image, Title: preset.Title})
		}
	}
	return tools
}

func generatedScript(node harness.Activity) requests.WorkflowActivity {
	script := requests.WorkflowActivity{
		Name: node.Name, Image: node.Image, Run: node.Command,
		CPULimit: "1", MemoryLimit: "256Mi",
		Metadata: map[string]any{"isolatedActivity": true},
	}
	if node.Tool == "" {
		return script
	}
	image := harnessImageKey(node.Image)
	for _, preset := range harnessToolCatalog {
		a := preset.Activity
		if image != "" && a.Name == node.Tool && a.Image == image {
			script.CPULimit = a.CPULimit
			script.MemoryLimit = a.MemoryLimit
			script.Metadata["activityPreset"] = a.Name
			break
		}
	}
	return script
}
