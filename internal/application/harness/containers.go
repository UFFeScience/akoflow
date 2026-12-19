package harness

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/google/go-containerregistry/pkg/name"
	"mvdan.cc/sh/v3/syntax"
)

var activityName = regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$")

var errNameCollision = errors.New("choose new unique activity names with room for repeat suffixes")

var errExternalInput = errors.New("The proposed download requires network access. Provide the source data in an allowed image or include a small input in the context, then retry.")

// Catch common impossible downloads before queuing them. Isolation itself
// is enforced by Docker independently of the command or the interpreter.
func offlineDownload(command string) bool {
	file, err := syntax.NewParser(syntax.Variant(syntax.LangPOSIX)).Parse(strings.NewReader(command), "")
	if err != nil {
		return false
	}
	found := false
	syntax.Walk(file, func(n syntax.Node) bool {
		call, ok := n.(*syntax.CallExpr)
		if found || !ok || len(call.Args) < 2 {
			return !found
		}
		args := call.Args
		if slices.Contains([]string{"command", "busybox"}, path.Base(outputLiteral(args[0]))) {
			args = args[1:]
		}
		switch path.Base(outputLiteral(args[0])) {
		case "curl", "wget", "aria2c":
			for _, arg := range args[1:] {
				value := strings.ToLower(outputLiteral(arg))
				if strings.HasPrefix(value, "http://") || strings.HasPrefix(value, "https://") || strings.HasPrefix(value, "ftp://") {
					found = true
					break
				}
			}
		}
		return !found
	})
	return found
}

func (r Request) validateContainers() error {
	if len(r.Containers) > 100 {
		return fmt.Errorf("allow at most 100 container images")
	}
	if r.WorkflowID != "" || r.CatalogVersion != "" || len(r.Activities) > 0 || r.RequiredActivity != "" {
		return fmt.Errorf("choose containers or existing activity templates, not both")
	}
	if r.Mode == "execute" && !r.ReviewSteps && !r.Autonomous {
		return fmt.Errorf("review each proposed command before running generated activities")
	}
	seen := map[string]bool{}
	for _, image := range r.Containers {
		if len(image) > 512 || image == "" || strings.HasPrefix(image, "-") || strings.Contains(image, "://") || strings.ContainsAny(image, " ?#\\\t\r\n") {
			return fmt.Errorf("use a plain OCI image reference without options or credentials")
		}
		ref, err := name.ParseReference(image)
		if err != nil || (strings.Contains(image, "@") && !strings.Contains(image, "@sha256:")) {
			return fmt.Errorf("invalid container image reference")
		}
		if seen[ref.Name()] {
			return fmt.Errorf("remove duplicate container images")
		}
		seen[ref.Name()] = true
	}
	return nil
}

func invalidCommandRune(r rune) bool {
	return (unicode.IsControl(r) && r != '\n' && r != '\t') || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r)
}

func validCommand(command string) bool {
	if len(command) > 4096 || strings.TrimSpace(command) == "" || strings.IndexFunc(command, invalidCommandRune) >= 0 {
		return false
	}
	parser := syntax.NewParser(syntax.Variant(syntax.LangPOSIX))
	file, err := parser.Parse(strings.NewReader(command), "")
	return err == nil && len(file.Stmts) > 0
}

// With only container permissions the agent authors ordinary native activities.
// It cannot supply workspace mounts, runtime flags, credentials or placement.
func (s State) generate(actions []Action) ([]Activity, error) {
	used := map[string]bool{}
	failed := map[string]bool{}
	for _, step := range s.History {
		for _, item := range step.Activities {
			if step.Failed {
				failed[item.Name] = true
			} else {
				used[item.Name] = true
			}
		}
	}
	var nodes []Activity
	for _, a := range actions {
		a.Name = strings.ReplaceAll(a.Name, "_", "-")
		if a.Template != "" || !activityName.MatchString(a.Name) {
			return nil, fmt.Errorf("supply a new name using 1–63 lowercase letters, digits or internal hyphens and omit template")
		}
		if !slices.Contains(s.Containers, a.Image) {
			return nil, fmt.Errorf("copy image exactly from containers")
		}
		if a.Tool != "" && !slices.ContainsFunc(s.Tools, func(t Tool) bool { return t.Name == a.Tool && t.Image == a.Image }) {
			return nil, fmt.Errorf("use a tool name and image from the same entry in tools or omit tool")
		}
		if !validCommand(a.Command) {
			return nil, fmt.Errorf("provide a valid POSIX sh command of 1–4096 bytes without hidden control characters")
		}
		if s.IsolatedActivities && offlineDownload(a.Command) {
			return nil, errExternalInput
		}
		count := a.Repeat
		if count == 0 {
			count = 1
		}
		if count < 1 || count > max(1, s.MaxPerTemplate) || count > s.ActivitiesLeft-len(nodes) {
			return nil, fmt.Errorf("stay within maxPerTemplate and remaining activities")
		}
		if s.Profile.ID == "cautious" && len(nodes)+count > 1 {
			return nil, fmt.Errorf("this profile allows only one activity per step")
		}
		parents, err := generatedParents(a.DependsOn, used)
		if err != nil {
			return nil, err
		}
		for i := 1; i <= count; i++ {
			id := a.Name
			if i > 1 {
				id = fmt.Sprintf("%s-%d", a.Name, i)
			}
			if used[id] || failed[id] || s.flowNames[id] || !activityName.MatchString(id) {
				return nil, errNameCollision
			}
			used[id] = true
			nodes = append(nodes, Activity{Name: id, Template: a.Name, Image: a.Image, Command: a.Command, DependsOn: parents, Tool: a.Tool})
		}
	}
	return nodes, nil
}

func generatedParents(refs []string, used map[string]bool) ([]string, error) {
	// Some models encode [] as [""]. Only the very first action has no
	// possible parent, so this cannot silently remove a dependency.
	if len(used) == 0 && len(refs) == 1 && refs[0] == "" {
		return []string{}, nil
	}
	parents := make([]string, 0, len(refs))
	for _, ref := range refs {
		parent := strings.ReplaceAll(ref, "_", "-")
		if len(used) == 0 {
			return nil, fmt.Errorf("dependsOn must be [] for the first activity. No earlier activity exists")
		}
		if !used[parent] || slices.Contains(parents, parent) {
			return nil, fmt.Errorf("dependsOn must reference distinct earlier activity names. Use [] for an independent activity")
		}
		parents = append(parents, parent)
	}
	return parents, nil
}
