package harness

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Keep the journal intact. The agent receives no historical command text and
// can only see names that the model proposed and the reviewer retained.
func (h History) forModel() History {
	copied := false
	for i, a := range h.Activities {
		if a.Command == "" && a.ProposedCommand == "" {
			continue
		}
		if !copied {
			h.Activities = slices.Clone(h.Activities)
			copied = true
		}
		names := redirectedOutputs(a.Command)
		if a.ProposedCommand != "" {
			proposed := redirectedOutputs(a.ProposedCommand)
			names = slices.DeleteFunc(proposed, func(name string) bool { return !slices.Contains(names, name) })
		}
		a.OutputFiles = names
		a.Command, a.ProposedCommand = "", ""
		h.Activities[i] = a
	}
	return h
}

// Keep the same boundary if an adapter directly encodes a historical step.
func (h History) MarshalJSON() ([]byte, error) {
	type wire History
	return json.Marshal(wire(h.forModel()))
}

var outputFilename = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)

// Inspect plain stdout redirections without executing or expanding any shell
// expression. A script we cannot parse simply contributes no file hints.
func redirectedOutputs(command string) []string {
	file, err := syntax.NewParser(syntax.Variant(syntax.LangPOSIX)).Parse(strings.NewReader(command), "")
	if err != nil {
		return nil
	}
	var names []string
	syntax.Walk(file, func(node syntax.Node) bool {
		if len(names) == 16 {
			return false
		}
		switch n := node.(type) {
		case *syntax.FuncDecl, *syntax.CmdSubst:
			return false
		case *syntax.Redirect:
			if n.Op != syntax.RdrOut && n.Op != syntax.AppOut || n.N != nil && n.N.Value != "1" {
				return false
			}
			name := outputLiteral(n.Word)
			if outputFilename.MatchString(name) && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		return true
	})
	return names
}

func outputLiteral(word *syntax.Word) string {
	if word == nil || len(word.Parts) != 1 {
		return ""
	}
	switch p := word.Parts[0].(type) {
	case *syntax.Lit:
		return p.Value
	case *syntax.SglQuoted:
		return p.Value
	case *syntax.DblQuoted:
		return (&syntax.Word{Parts: p.Parts}).Lit()
	default:
		return ""
	}
}
