package macroplan

import (
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	"ptah.run/sqlsyntax/pgsyntax"

	"github.com/stokaro/ptah-duckdb-plugin/internal/macroobject"
)

type macroStep struct {
	id            *protocol.StepIdentity
	schema, name  string
	before, after *macroobject.Definition
}

func macroDependencies(steps []macroStep) ([]*protocol.PlanningDependency, error) {
	var dependencies []*protocol.PlanningDependency
	for i, caller := range steps {
		for j, callee := range steps {
			if i == j {
				continue
			}
			dependency, err := macroDependency(caller, callee)
			if err != nil {
				return nil, err
			}
			if dependency != nil {
				dependencies = append(dependencies, dependency)
			}
		}
	}
	return dependencies, nil
}

func macroDependency(caller, callee macroStep) (*protocol.PlanningDependency, error) {
	if callsMacro(caller.after, caller.schema, callee) {
		if callee.after == nil {
			return nil, fmt.Errorf("macro %q.%q references the removed macro %q.%q", caller.schema, caller.name, callee.schema, callee.name)
		}
		return &protocol.PlanningDependency{Before: proto.CloneOf(callee.id), After: proto.CloneOf(caller.id)}, nil
	}
	if callee.after == nil && callsMacro(caller.before, caller.schema, callee) {
		return &protocol.PlanningDependency{Before: proto.CloneOf(caller.id), After: proto.CloneOf(callee.id)}, nil
	}
	return nil, nil
}

func callsMacro(definition *macroobject.Definition, schema string, callee macroStep) bool {
	if definition == nil {
		return false
	}
	return hasCall(definition.Body, schema, callee) || slices.ContainsFunc(definition.Parameters, func(parameter macroobject.Parameter) bool {
		return parameter.Default != nil && hasCall(*parameter.Default, schema, callee)
	})
}

func hasCall(expression, schema string, callee macroStep) bool {
	tokens, err := pgsyntax.Scan(expression, pgsyntax.Options{PlainContinuations: true})
	if err != nil {
		return false
	}
	tokens = slices.DeleteFunc(tokens, func(token pgsyntax.Token) bool {
		return token.Kind == pgsyntax.Whitespace || token.Kind == pgsyntax.LineComment || token.Kind == pgsyntax.BlockComment
	})
	for i, token := range tokens {
		if i+1 == len(tokens) || tokens[i+1].Text(expression) != "(" || !strings.EqualFold(word(expression, token), callee.name) {
			continue
		}
		if i >= 2 && tokens[i-1].Text(expression) == "." {
			if strings.EqualFold(word(expression, tokens[i-2]), callee.schema) {
				return true
			}
			continue
		}
		if strings.EqualFold(schema, callee.schema) || strings.EqualFold(callee.schema, "main") {
			return true
		}
	}
	return false
}

func word(expression string, token pgsyntax.Token) string {
	switch token.Kind {
	case pgsyntax.Word:
		return token.Text(expression)
	case pgsyntax.QuotedIdentifier:
		text := token.Text(expression)
		if strings.HasPrefix(text, `"`) {
			return strings.ReplaceAll(text[1:len(text)-1], `""`, `"`)
		}
	}
	return ""
}
