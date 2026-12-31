package requests

import (
	"fmt"
	"strings"
)

// Keep the operator in the portable definition, but schedule every authored
// call in its own image. Only the preceding call's exit codes are needed to
// decide which part of a try/catch/finally sequence should run next.
type recoveryCall struct {
	phase                string
	first, last, recover bool
}

func isolatedTry(s Step) []Step {
	var result []Step
	appendPhase := func(phase string, calls []Step) {
		for i, call := range calls {
			c := &recoveryCall{phase: phase, first: len(result) == 0}
			c.recover = phase == "catch" && i == len(calls)-1 && s.Mode != "compensate"
			result = append(result, Step{Activity: call.Activity, recovery: c})
		}
	}
	appendPhase("try", s.Steps)
	appendPhase("catch", s.Catch)
	appendPhase("finally", s.Finally)
	result[len(result)-1].recovery.last = true
	return result
}

func (exp *flowExpansion) recoveryScript(c *recoveryCall, path, command string) string {
	var script strings.Builder
	script.WriteString("rc=0\nhandler=0\n")
	if !c.first {
		fmt.Fprintf(&script, "read -r rc handler < \"$AKOFLOW_ROOT/flow-files/%s/.ako-status\" || exit 2\n", exp.recoveryPath)
		script.WriteString("[[ $rc =~ ^[0-9]{1,3}$ && $handler =~ ^[0-9]{1,3}$ ]] || exit 2\n")
	}
	run := "bash -c " + shellLiteral(command)
	switch c.phase {
	case "try":
		script.WriteString("if ((rc==0)); then " + run + " || rc=$?; fi\n")
	case "catch":
		script.WriteString("if ((rc!=0 && handler==0)); then AKOFLOW_ERROR=$rc " + run + " || handler=$?; fi\n")
		if c.recover {
			script.WriteString("rc=$handler\n")
		}
	case "finally":
		script.WriteString(run + " || rc=$?\n")
	}
	if c.last {
		script.WriteString("exit \"$rc\"")
	} else {
		script.WriteString("printf '%d %d\\n' \"$rc\" \"$handler\" > .ako-status")
	}
	exp.recoveryPath = path
	return script.String()
}
