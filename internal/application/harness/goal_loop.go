package harness

import (
	"errors"
	"slices"
	"strings"
)

var ErrBatchFailed = errors.New("failed during native execution")
var errGoalUnconfirmed = errors.New("goal not confirmed")

// An unsatisfied input is distinct from a malformed decision. Retrying the
// same search in another empty workspace cannot supply the missing file.
func (s State) blockedDecision(d Decision, lastAttempt bool) (string, error) {
	reason := strings.TrimSpace(d.BlockedReason)
	if reason == "" && s.IsolatedActivities && !s.CheckOnly && len(d.Actions) == 0 && (!d.Done || s.GoalLoop && lastAttempt) {
		reason = strings.TrimSpace(d.Reason)
	}
	if reason == "" {
		return "", nil
	}
	if !s.IsolatedActivities || s.Feedback != "" || len(d.Actions) > 0 || len(d.Flow) > 0 ||
		len(reason) > 1500 || strings.IndexFunc(reason, invalidCommandRune) >= 0 || d.Done && d.BlockedReason != "" {
		return "", errors.New("give a short blockedReason only when no action is possible, omit flow and set done=false")
	}
	return reason, nil
}

func (s *State) observe(step Step) {
	h := History{Activities: step.Activities, Observation: step.Observation, Failed: step.Status == "failed"}.forModel()
	if s.Mode == "compose" && s.IsolatedActivities && !h.Failed {
		// Reuse the model's design rationale, never the command text or manual edits.
		h.Assessment = step.Reason
	}
	s.StepsLeft--
	for _, node := range step.Activities {
		if step.Flow == nil {
			s.ActivitiesLeft -= max(1, node.ActivityCount)
		}
		if node.Template == s.RequiredActivity {
			s.RequiredActivity = ""
		}
	}
	if step.Flow != nil {
		s.ActivitiesLeft -= len(step.Flow.Nodes)
		if !h.Failed {
			// The workflow exposes one block name to subsequent DAG nodes.
			h.Activities = []Activity{{Name: step.Flow.Name, Image: step.Activities[0].Image}}
			s.flowNames = map[string]bool{}
			for _, script := range step.Activities {
				s.flowNames[script.Name] = true
			}
			for _, node := range step.Flow.Nodes {
				s.flowNames[node.Name], s.flowNames[node.Script] = true, true
			}
			s.Operators = false
		}
	}
	if s.GoalLoop {
		h.Evidence = step.Evidence
		internal := make(map[string]bool)
		if s.IsolatedActivities && step.Flow != nil {
			for _, n := range step.Flow.Nodes {
				for _, parent := range n.DependsOn {
					internal[parent] = true
				}
			}
		}
		for i, node := range h.Activities {
			h.Activities[i].OutputFiles = nil
			for _, e := range h.Evidence {
				if h.Failed || internal[e.Name] || step.Flow == nil && node.Name != e.Name {
					continue
				}
				for _, f := range e.Files {
					names := h.Activities[i].OutputFiles
					if len(names) < 16 && !slices.Contains(names, f.Name) {
						h.Activities[i].OutputFiles = append(names, f.Name)
					}
				}
			}
		}
		// Keep full excerpts in the journal, but only recent samples in the prompt.
		if n := len(s.History); n >= 2 {
			s.History[n-2].Evidence = nil
		}
		s.CheckOnly = !h.Failed
	}
	s.History = append(s.History, h)
}

func (s State) validateAssessment(d Decision) error {
	if s.CheckOnly && len(d.Actions) != 0 {
		return errors.New("assess the latest result only. Omit actions and set done according to the evidence")
	}
	if s.GoalLoop && !s.CheckOnly && len(d.Actions) == 0 {
		return errors.New("propose the next activity, or return actions=[] and done=false with the reason if a required input or tool is unavailable")
	}
	return nil
}

// No step can execute during assessment. Even the last batch has to be
// evaluated against the actual results before we can mark the goal complete.
func (s *State) recordAssessment(r *Run, reason string, done bool, save func() error) (bool, error) {
	current := &r.Steps[len(r.Steps)-1]
	current.Assessment, current.GoalMet = reason, done
	if done {
		r.Summary = reason
		return true, nil
	}
	if s.StepsLeft == 0 || s.ActivitiesLeft == 0 {
		r.Summary = "Run limit reached before the model could confirm the goal. " + reason
		return true, errGoalUnconfirmed
	}
	s.History[len(s.History)-1].Assessment = reason
	s.CheckOnly = false
	err := save()
	return err != nil, err
}
