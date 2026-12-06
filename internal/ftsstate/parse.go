package ftsstate

import (
	"fmt"
	"slices"
	"strings"

	"ptah.run/sqlsyntax/pgsyntax"

	"github.com/stokaro/ptah-duckdb-plugin/internal/sqltext"
)

// ParseDeclaration reads the supported persistent configuration of a single
// PRAGMA CREATE_FTS_INDEX. It does not evaluate arbitrary arguments, allow
// an overwrite, or infer the settings of an existing index.
func ParseDeclaration(text string) (Definition, error) {
	statements, err := sqltext.Split(text)
	if err != nil || len(statements) != 1 {
		return Definition{}, fmt.Errorf("a DuckDB FTS declaration needs one CREATE_FTS_INDEX pragma")
	}
	return parseDeclaration(statements[0])
}

func parseDeclaration(statement sqltext.Statement) (Definition, error) {
	words := statement.Words
	if len(words) < 9 || !slices.Equal(words[:3], []string{"PRAGMA", "CREATE_FTS_INDEX", "("}) || words[len(words)-1] != ")" {
		return Definition{}, fmt.Errorf("a DuckDB FTS declaration needs one CREATE_FTS_INDEX pragma")
	}
	arguments := statement.SourceWords[3 : len(words)-1]
	schema, table, err := sourceName(arguments[0])
	if err != nil {
		return Definition{}, err
	}
	id, err := literal(arguments[2])
	if err != nil || arguments[1] != "," || arguments[3] != "," {
		return Definition{}, fmt.Errorf("a DuckDB FTS declaration needs literal source table and identifier arguments")
	}
	definition := Definition{Schema: schema, Table: table, Identifier: id}
	if err := parseArguments(arguments[4:], &definition); err != nil {
		return Definition{}, err
	}
	return definition, definition.Validate()
}

func parseArguments(arguments []string, definition *Definition) error {
	options := make(map[string]bool)
	for {
		part, rest := splitArgument(arguments)
		switch len(part) {
		case 1:
			field, err := literal(part[0])
			if err != nil || len(options) != 0 {
				return fmt.Errorf("FTS text columns must be string literals before the options")
			}
			definition.Fields = append(definition.Fields, field)
		case 3:
			key := asciiFold(part[0])
			if options[key] || part[1] != "=" {
				return fmt.Errorf("invalid or repeated FTS index option %q", key)
			}
			if err := setOption(definition, key, part[2]); err != nil {
				return err
			}
			options[key] = true
		default:
			return fmt.Errorf("unsupported FTS index argument")
		}
		if rest == nil {
			break
		}
		arguments = rest
	}
	for _, key := range []string{"stemmer", "stopwords", "ignore", "strip_accents", "lower"} {
		if !options[key] {
			return fmt.Errorf("a DuckDB FTS declaration must state its %s option", key)
		}
	}
	return nil
}

func splitArgument(arguments []string) (argument, rest []string) {
	comma := slices.Index(arguments, ",")
	if comma == -1 {
		return arguments, nil
	}
	return arguments[:comma], arguments[comma+1:]
}

func setOption(definition *Definition, key, written string) error {
	switch key {
	case "stemmer", "stopwords", "ignore":
		value, err := literal(written)
		if err != nil {
			return fmt.Errorf("FTS option %q needs a string literal", key)
		}
		switch key {
		case "stemmer":
			definition.Stemmer = asciiFold(value)
		case "stopwords":
			definition.Stopwords = asciiFold(value)
		case "ignore":
			definition.Ignore = value
		}
	case "lower", "strip_accents":
		boolean := asciiFold(written)
		if boolean != "true" && boolean != "false" {
			return fmt.Errorf("FTS option %q needs TRUE or FALSE", key)
		}
		if key == "lower" {
			definition.Lower = boolean == "true"
		} else {
			definition.StripAccents = boolean == "true"
		}
	default:
		return fmt.Errorf("unsupported FTS index option %q", key)
	}
	return nil
}

func literal(text string) (string, error) {
	if len(text) < 2 || text[0] != '\'' || text[len(text)-1] != '\'' {
		return "", fmt.Errorf("expected a SQL string literal")
	}
	return strings.ReplaceAll(text[1:len(text)-1], "''", "'"), nil
}

func sourceName(written string) (schema, table string, err error) {
	text, err := literal(written)
	if err != nil {
		return "", "", err
	}
	tokens, err := pgsyntax.Scan(text, pgsyntax.Options{})
	if err != nil {
		return "", "", err
	}
	tokens = slices.DeleteFunc(tokens, func(token pgsyntax.Token) bool { return token.Kind == pgsyntax.Whitespace })
	switch {
	case len(tokens) == 1 && identifier(tokens[0], text) != "":
		return "main", identifier(tokens[0], text), nil
	case len(tokens) == 3 && tokens[1].Text(text) == "." && identifier(tokens[0], text) != "" && identifier(tokens[2], text) != "":
		return identifier(tokens[0], text), identifier(tokens[2], text), nil
	default:
		return "", "", fmt.Errorf("the FTS source must name one table in the current database")
	}
}

func identifier(token pgsyntax.Token, text string) string {
	word := token.Text(text)
	switch token.Kind {
	case pgsyntax.Word:
		return word
	case pgsyntax.QuotedIdentifier:
		if strings.HasPrefix(word, `"`) {
			return strings.ReplaceAll(word[1:len(word)-1], `""`, `"`)
		}
	}
	return ""
}
