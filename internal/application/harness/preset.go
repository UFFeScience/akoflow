package harness

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var ErrPresetConflict = errors.New("preset name already exists or the revision changed. Reload the presets and try again")

type Preset struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Revision  int       `json:"revision"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	Request   Request   `json:"request"`
}

type PresetInput struct {
	Name string `json:"name"`
	// Required for edits. Omit when creating a new preset.
	Revision int     `json:"revision,omitempty"`
	Request  Request `json:"request"`
}

func (input *PresetInput) Validate(editing bool) error {
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || utf8.RuneCountInString(input.Name) > 80 || strings.IndexFunc(input.Name, unicode.IsControl) >= 0 {
		return errors.New("enter a preset name of 1 to 80 characters without control characters")
	}
	if editing && input.Revision < 1 || !editing && input.Revision != 0 {
		return errors.New("supply the saved revision only when updating a preset")
	}
	if input.Request.MaxPerTemplate == 0 {
		input.Request.MaxPerTemplate = 1
	}
	if input.Request.GoalLoop || input.Request.Autonomous {
		input.Request.GoalLoop, input.Request.Autonomous = false, false
		input.Request.ReviewSteps = true
	}
	_, err := input.Request.Validate()
	return err
}

type Presets interface {
	ListPresets(context.Context) ([]Preset, error)
	GetPreset(context.Context, string) (Preset, error)
	SavePreset(context.Context, string, PresetInput) (Preset, error)
	DeletePreset(context.Context, string, int) error
}
