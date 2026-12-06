// Package macrostate keeps the persistent CREATE MACRO source that DuckDB's
// SQL catalog does not expose completely. In DuckDB 2.0 duckdb_functions()
// reports parameter names, parameter types and the body, but not parameter
// default expressions.
package macrostate

import (
	"fmt"
	"slices"
	"strings"

	"github.com/stokaro/ptah-duckdb-plugin/internal/sqltext"
)

// Source is the source-only part of one persistent macro definition.
// DuckDB's live catalog remains authoritative for the macro's existence,
// parameter list, types, kind and body.
type Source struct {
	Schema   string
	Name     string
	Defaults map[string]string
	SQL      string
}

// Change is one successful statement's effect on the source inventory.
type Change struct {
	Schema    string
	Name      string
	Create    *Source
	Temporary bool
}

// Changes reads persistent CREATE/DROP MACRO statements from SQL. Other
// statements have no source-inventory effect. The default schema resolves an
// unqualified macro name exactly as the connection that ran the statement did.
func Changes(text, defaultSchema string) ([]Change, error) {
	statements, err := sqltext.Split(text)
	if err != nil {
		return nil, err
	}
	var result []Change
	for _, statement := range statements {
		change, macro, err := parse(statement.SourceWords, text[statement.Start:statement.End], defaultSchema)
		if err != nil {
			return nil, err
		}
		if macro {
			result = append(result, change)
		}
	}
	return result, nil
}

// Sources reads the canonical CREATE MACRO statements of an exported
// schema.sql file.
func Sources(text string) ([]Source, error) {
	changes, err := Changes(text, "main")
	if err != nil {
		return nil, err
	}
	result := make([]Source, 0, len(changes))
	for _, change := range changes {
		if change.Create != nil && !change.Temporary {
			result = append(result, *change.Create)
		}
	}
	return result, nil
}

func parse(words []string, raw, defaultSchema string) (Change, bool, error) {
	if len(words) < 2 {
		return Change{}, false, nil
	}
	upper := make([]string, len(words))
	for i, word := range words {
		upper[i] = strings.ToUpper(word)
	}
	switch upper[0] {
	case "CREATE":
		return parseCreate(words, upper, raw, defaultSchema)
	case "DROP":
		return parseDrop(words, upper, defaultSchema)
	default:
		return Change{}, false, nil
	}
}

func parseCreate(words, upper []string, raw, defaultSchema string) (Change, bool, error) {
	pos := 1
	_ = consumePair(upper, &pos, "OR", "REPLACE")
	temporary := consume(upper, &pos, "TEMP") || consume(upper, &pos, "TEMPORARY")
	if !consume(upper, &pos, "MACRO") && !consume(upper, &pos, "FUNCTION") {
		return Change{}, false, nil
	}
	consumeTriple(upper, &pos, "IF", "NOT", "EXISTS")
	schema, name, err := qualifiedName(words, &pos, defaultSchema)
	if err != nil {
		return Change{}, true, err
	}
	if pos >= len(words) || words[pos] != "(" {
		return Change{}, true, fmt.Errorf("CREATE MACRO %s.%s has no parameter list", schema, name)
	}
	defaults, err := parameterDefaults(words, &pos)
	if err != nil {
		return Change{}, true, fmt.Errorf("CREATE MACRO %s.%s: %w", schema, name, err)
	}
	source := &Source{Schema: schema, Name: name, Defaults: defaults, SQL: strings.TrimSpace(raw)}
	return Change{Schema: schema, Name: name, Create: source, Temporary: temporary}, true, nil
}

func parseDrop(words, upper []string, defaultSchema string) (Change, bool, error) {
	pos := 1
	if !consume(upper, &pos, "MACRO") && !consume(upper, &pos, "FUNCTION") {
		return Change{}, false, nil
	}
	consumeTriple(upper, &pos, "IF", "EXISTS", "")
	// DuckDB also accepts DROP MACRO TABLE. It is still one macro inventory
	// entry and inspection will refuse its live table_macro form.
	consume(upper, &pos, "TABLE")
	schema, name, err := qualifiedName(words, &pos, defaultSchema)
	if err != nil {
		return Change{}, true, err
	}
	return Change{Schema: schema, Name: name}, true, nil
}

func qualifiedName(words []string, pos *int, defaultSchema string) (schema, name string, err error) {
	var parts []string
	for *pos < len(words) {
		word := words[*pos]
		if word == "(" || word == ";" {
			break
		}
		if word == "." {
			(*pos)++
			continue
		}
		identifier, err := decodeIdentifier(word)
		if err != nil {
			return "", "", err
		}
		parts = append(parts, identifier)
		(*pos)++
		if *pos >= len(words) || words[*pos] != "." {
			break
		}
	}
	switch len(parts) {
	case 1:
		return defaultSchema, parts[0], nil
	case 2:
		return parts[0], parts[1], nil
	case 3:
		return parts[1], parts[2], nil
	default:
		return "", "", fmt.Errorf("a macro name must have one to three identifier parts")
	}
}

func decodeIdentifier(word string) (string, error) {
	if len(word) >= 2 && word[0] == '"' && word[len(word)-1] == '"' {
		return strings.ReplaceAll(word[1:len(word)-1], `""`, `"`), nil
	}
	if word == "" || strings.ContainsAny(word, "'`()[],;:=") {
		return "", fmt.Errorf("%q is not a macro identifier", word)
	}
	return word, nil
}

func parameterDefaults(words []string, pos *int) (map[string]string, error) {
	if words[*pos] != "(" {
		return nil, fmt.Errorf("a parameter list must start with '('")
	}
	start := *pos + 1
	depth := 1
	var parameters [][]string
	for i := start; i < len(words); i++ {
		switch words[i] {
		case "(":
			depth++
		case ")":
			depth--
			if depth == 0 {
				if i > start {
					parameters = append(parameters, slices.Clone(words[start:i]))
				}
				*pos = i + 1
				return defaults(parameters)
			}
		case ",":
			if depth == 1 {
				parameters = append(parameters, slices.Clone(words[start:i]))
				start = i + 1
			}
		}
	}
	return nil, fmt.Errorf("a parameter list is not closed")
}

func defaults(parameters [][]string) (map[string]string, error) {
	result := make(map[string]string)
	for _, parameter := range parameters {
		if len(parameter) == 0 {
			return nil, fmt.Errorf("an empty parameter")
		}
		name, err := decodeIdentifier(parameter[0])
		if err != nil {
			return nil, err
		}
		assignment := -1
		for i := 1; i < len(parameter); i++ {
			if parameter[i] == ":=" {
				assignment = i
				break
			}
			if i+1 < len(parameter) && parameter[i] == ":" && parameter[i+1] == "=" {
				assignment = i
				break
			}
		}
		if assignment < 0 {
			continue
		}
		value := assignment + 1
		if parameter[assignment] == ":" {
			value++
		}
		if value == len(parameter) {
			return nil, fmt.Errorf("parameter %q has an empty default", name)
		}
		result[fold(name)] = strings.Join(parameter[value:], " ")
	}
	return result, nil
}

func consume(words []string, pos *int, word string) bool {
	if *pos >= len(words) || words[*pos] != word {
		return false
	}
	(*pos)++
	return true
}

func consumePair(words []string, pos *int, first, second string) bool {
	if *pos+1 >= len(words) || words[*pos] != first || words[*pos+1] != second {
		return false
	}
	*pos += 2
	return true
}

func consumeTriple(words []string, pos *int, first, second, third string) bool {
	if third == "" {
		return consumePair(words, pos, first, second)
	}
	if *pos+2 >= len(words) || words[*pos] != first || words[*pos+1] != second || words[*pos+2] != third {
		return false
	}
	*pos += 3
	return true
}

func fold(value string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, value)
}
