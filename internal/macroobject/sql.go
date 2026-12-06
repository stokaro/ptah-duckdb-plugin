package macroobject

import (
	"fmt"
	"strings"

	protocol "ptah.run/provider-sdk/protocol/experimental"
)

// Statement renders a normalized macro operation as one DuckDB statement.
func Statement(value *protocol.NormalizedValue) (string, error) {
	normalized, err := Normalize(&protocol.ValueInput{Id: value.GetId(), Representation: protocol.ValueInput_OPERATION, Value: value.GetValue()})
	if err != nil {
		return "", err
	}
	pair, err := decodePair(normalized.GetValue().GetPayload())
	if err != nil {
		return "", err
	}
	owner := normalized.GetValue().GetOwner()
	qualified := quote(owner.GetSchema()) + "." + quote(owner.GetName())
	switch {
	case pair.Before == nil:
		return create("CREATE MACRO ", qualified, *pair.After), nil
	case pair.After == nil:
		return "DROP MACRO " + qualified, nil
	default:
		return create("CREATE OR REPLACE MACRO ", qualified, *pair.After), nil
	}
}

func create(prefix, qualified string, definition Definition) string {
	parameters := make([]string, 0, len(definition.Parameters))
	for _, parameter := range definition.Parameters {
		part := quote(parameter.Name)
		if parameter.Type != "" && !strings.EqualFold(parameter.Type, "ANY") {
			part += " " + parameter.Type
		}
		if parameter.Default != nil {
			part += " := " + *parameter.Default
		}
		parameters = append(parameters, part)
	}
	return fmt.Sprintf("%s%s(%s) AS (%s)", prefix, qualified, strings.Join(parameters, ", "), definition.Body)
}

func quote(identifier string) string { return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"` }
