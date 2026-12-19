package requests

import (
	"fmt"
	"github.com/UFFeScience/akoflow/internal/domain"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type FlowFile struct {
	Path string `json:"path"`
}
type Flow struct {
	Blocks    map[string][]Step `json:"blocks,omitempty"`
	Placement string            `json:"placement,omitempty"`
	Name      string            `json:"name,omitempty"`
	DependsOn []string          `json:"dependsOn,omitempty"`
	Steps     []Step            `json:"steps"`
}
type Step struct {
	recovery  *recoveryCall
	OnSuccess string `json:"onSuccess,omitempty"`
	OperatorSpec
	op            string
	embeddedCalls []string
	dynamicCalls  bool
	env           map[string]string
	fork          [][]Step
	lane          int
	limit         int
	gate          string
	waitSeconds   float64

	ID       string            `json:"id,omitempty"`
	Activity string            `json:"activity,omitempty"`
	Inputs   map[string]string `json:"inputs,omitempty"`
	Repeat   *Repeat           `json:"repeat,omitempty"`
	If       *Step             `json:"if,omitempty"`
	Then     []Step            `json:"then,omitempty"`
	Else     []Step            `json:"else,omitempty"`
}
type Repeat struct {
	before        string
	MaxIterations int               `json:"maxIterations"`
	Steps         []Step            `json:"steps"`
	Until         *Step             `json:"until,omitempty"`
	Outputs       map[string]string `json:"outputs,omitempty"`
}
type Trigger struct {
	ID       string `json:"id"`
	Schedule struct {
		Cron     string `json:"cron"`
		Timezone string `json:"timezone"`
		Overlap  string `json:"overlap"`
	} `json:"schedule"`
}
type scheduleTemplate struct {
	Trigger   Trigger `json:"trigger"`
	Frequency string  `json:"frequency"`
	LocalTime string  `json:"localTime"`
	Weekday   int     `json:"weekday"`
	TimeZone  string  `json:"timeZone"`
}

var flowName = regexp.MustCompile("^[a-zA-Z0-9_-]+$")
var fileName = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$")

func scheduleTemplates(triggers []Trigger) ([]scheduleTemplate, error) {
	var result []scheduleTemplate
	seen := map[string]bool{}
	for _, t := range triggers {
		s := t.Schedule
		f := strings.Fields(s.Cron)
		_, err := time.LoadLocation(s.Timezone)
		if !flowName.MatchString(t.ID) || seen[t.ID] || err != nil || s.Timezone == "" || s.Timezone == "Local" || s.Overlap != "skip" || len(f) != 5 || f[2] != "*" || f[3] != "*" {
			return nil, fmt.Errorf("invalid trigger %q: use a unique id, daily or weekly cron, IANA timezone and overlap skip", t.ID)
		}
		seen[t.ID] = true
		m, e := strconv.Atoi(f[0])
		h, e2 := strconv.Atoi(f[1])
		if e != nil || e2 != nil || m < 0 || m > 59 || h < 0 || h > 23 {
			return nil, fmt.Errorf("invalid trigger time")
		}
		v := scheduleTemplate{Trigger: t, Frequency: "daily", LocalTime: fmt.Sprintf("%02d:%02d", h, m), TimeZone: s.Timezone}
		if f[4] != "*" {
			d, err := strconv.Atoi(f[4])
			if err != nil || d < 0 || d > 6 {
				return nil, fmt.Errorf("weekday must be 0 through 6")
			}
			v.Frequency = "weekly"
			v.Weekday = d
		}
		result = append(result, v)
	}
	return result, nil
}

type flowCompiler struct {
	strings.Builder
	callIndex  int
	activities map[string]WorkflowActivity
}

func compileFlow(s WorkflowSpec) (WorkflowActivity, error) {
	var result WorkflowActivity
	if s.Image == "" || len(s.DataDependencies) > 0 {
		return result, fmt.Errorf("Bash flow requires spec.image and step input bindings")
	}
	c := flowCompiler{activities: map[string]WorkflowActivity{}}
	for _, a := range s.Activities {
		if !flowName.MatchString(a.Name) ||
			c.activities[a.Name].Name != "" ||
			strings.TrimSpace(a.Run) == "" ||
			a.Image != "" ||
			len(a.Command.Arguments) > 0 || len(a.Command.Environment) > 0 || a.Command.Image != "" || a.Command.WorkingDirectory != "" || a.Command.ResolvedExecutable != nil ||
			a.Command.Entrypoint != "" ||
			a.Command.Executable != nil ||
			len(a.DependsOn) > 0 ||
			a.Simulation != nil ||
			a.ActivityType != "" ||
			len(a.Metadata) > 0 ||
			a.Runtime != "" ||
			a.ResourceSelector != "" ||
			a.KeepDisk ||
			a.MountPath != "" ||
			a.WorkspaceSeedPath != "" ||
			len(a.ExpectedOutputs) > 0 {
			return result, fmt.Errorf("flow requires unique named run scripts using the shared image: %q", a.Name)
		}
		for _, files := range []map[string]FlowFile{a.Inputs, a.Outputs} {
			for k, f := range files {
				if !flowName.MatchString(k) || !fileName.MatchString(f.Path) {
					return result, fmt.Errorf("invalid file binding for %s", a.Name)
				}
			}
		}
		if a.CPULimit != "" {
			if result.CPULimit != "" && result.CPULimit != a.CPULimit {
				return result, fmt.Errorf("flow requires shared CPU limit")
			}
			result.CPULimit = a.CPULimit
		}
		if a.MemoryLimit != "" {
			if result.MemoryLimit != "" && result.MemoryLimit != a.MemoryLimit {
				return result, fmt.Errorf("flow requires shared memory limit")
			}
			result.MemoryLimit = a.MemoryLimit
		}
		c.activities[a.Name] = a
	}
	c.WriteString("set -eu\nwork=$(mktemp -d)\ntrap 'rm -rf -- \"$work\"' EXIT\ncd \"$work\"\n")
	if err := c.steps(s.Flow.Steps, map[string]string{}, 0); err != nil {
		return result, err
	}
	if c.Len() > 120000 {
		return result, fmt.Errorf("compiled Bash flow exceeds the command size limit")
	}
	result.Name = "bash-flow"
	result.Command = domain.ActivityCommand{Entrypoint: "bash", Arguments: []string{"-c", c.String()}}
	return result, nil
}

func (c *flowCompiler) call(s Step, refs map[string]string, condition bool) error {
	a, ok := c.activities[s.Activity]
	if !ok || s.Repeat != nil || s.If != nil || len(s.Then)+len(s.Else) > 0 || len(a.Inputs) != len(s.Inputs) {
		return fmt.Errorf("invalid activity call %q or missing inputs", s.Activity)
	}
	c.callIndex++
	dir := fmt.Sprintf("step%d", c.callIndex)
	fmt.Fprintf(c, "cd \"$work\"\nrm -rf %s\nmkdir %s\ncd %s\n", dir, dir, dir)
	for _, key := range slices.Sorted(maps.Keys(a.Inputs)) {
		source := refs[s.Inputs[key]]
		if source == "" {
			return fmt.Errorf("unresolved input %s.%s", a.Name, key)
		}
		fmt.Fprintf(c, "cp ../%s %s || exit 2\n", source, a.Inputs[key].Path)
	}
	fmt.Fprintf(c, "echo 'Activity %s'\n", a.Name)
	script := strings.ReplaceAll(a.Run, "'", "'\\''")
	if condition {
		fmt.Fprintf(c, "status=0\nbash -c '%s' || status=$?\necho \"Decision %s exit=$status\"\nif ((status > 1)); then exit \"$status\"; fi\n", script, a.Name)
	} else {
		fmt.Fprintf(c, "bash -c '%s'\n", script)
	}
	for _, key := range slices.Sorted(maps.Keys(a.Outputs)) {
		f := a.Outputs[key]
		fmt.Fprintf(c, "test -f %s || exit 2\n", f.Path)
		if s.ID != "" {
			refs["steps."+s.ID+".outputs."+key] = dir + "/" + f.Path
		}
	}
	return nil
}

func copyRefs(refs map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range refs {
		out[k] = v
	}
	return out
}

func (c *flowCompiler) steps(steps []Step, refs map[string]string, depth int) error {
	if len(steps) == 0 || depth > 12 {
		return fmt.Errorf("empty or excessively nested flow")
	}
	seen := map[string]bool{}
	for _, s := range steps {
		if s.ID != "" {
			if !flowName.MatchString(s.ID) || seen[s.ID] {
				return fmt.Errorf("invalid or duplicate step %q", s.ID)
			}
			seen[s.ID] = true
		}
		if len(s.fork) > 0 {
			for _, branch := range s.fork {
				if err := c.steps(branch, copyRefs(refs), depth+1); err != nil {
					return err
				}
			}
			continue
		}
		if s.Activity != "" {
			if err := c.call(s, refs, false); err != nil {
				return err
			}
			continue
		}
		if len(s.Inputs) > 0 {
			return fmt.Errorf("inputs belong to an activity call")
		}
		if r := s.Repeat; r != nil {
			if s.If != nil || len(s.Then)+len(s.Else) > 0 || r.MaxIterations < 1 || r.MaxIterations > 10000 {
				return fmt.Errorf("invalid repeat: use 1 to 10000 iterations")
			}
			inner := copyRefs(refs)
			fmt.Fprintf(c, "saved%d=${AKOFLOW_ITERATION-}\n", depth)
			fmt.Fprintf(c, "for ((i%d=1;i%d<=%d;i%d++)); do\nexport AKOFLOW_ITERATION=$i%d\necho \"Iteration %s $AKOFLOW_ITERATION\"\n", depth, depth, r.MaxIterations, depth, depth, s.ID)
			if err := c.steps(r.Steps, inner, depth+1); err != nil {
				return err
			}
			if r.Until != nil {
				if err := c.call(*r.Until, inner, true); err != nil {
					return err
				}
				c.WriteString("if ((status == 0)); then break; fi\n")
			}
			fmt.Fprintf(c, "done\nexport AKOFLOW_ITERATION=$saved%d\n", depth)
			for k, ref := range r.Outputs {
				if inner[ref] == "" || s.ID == "" || !flowName.MatchString(k) {
					return fmt.Errorf("invalid repeat output %s", k)
				}
				refs["steps."+s.ID+".outputs."+k] = inner[ref]
			}
		} else if s.If != nil {
			if err := c.call(*s.If, refs, true); err != nil {
				return err
			}
			c.WriteString("if ((status == 0)); then\n")
			if err := c.steps(s.Then, copyRefs(refs), depth+1); err != nil {
				return err
			}
			if len(s.Else) > 0 {
				c.WriteString("else\n")
				if err := c.steps(s.Else, copyRefs(refs), depth+1); err != nil {
					return err
				}
			}
			c.WriteString("fi\n")
		} else {
			return fmt.Errorf("expected activity, repeat or if")
		}
	}
	return nil
}
