package tinyvec

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type filterSQL struct {
	args []any
}

func compileSearchFilter(options SearchOptions) (string, []any, error) {
	var filter filterSQL
	var conditions []string
	for field, raw := range options.Where {
		key, err := parseFilterScalar(raw)
		if err != nil {
			return "", nil, fmt.Errorf("metadata filter for %q: %w", field, err)
		}
		conditions = append(conditions, metadataExpression(field)+" = ?")
		filter.args = append(filter.args, key)
	}
	if len(options.Filter) != 0 {
		condition, err := filter.parse(options.Filter)
		if err != nil {
			return "", nil, err
		}
		conditions = append(conditions, condition)
	}
	if len(conditions) == 0 {
		return "", nil, nil
	}
	return " AND " + strings.Join(conditions, " AND "), filter.args, nil
}

func (f *filterSQL) parse(raw json.RawMessage) (string, error) {
	var node map[string]json.RawMessage
	if err := json.Unmarshal(raw, &node); err != nil {
		return "", fmt.Errorf("invalid filter expression: %w", err)
	}
	if fieldJSON, ok := node["field"]; ok && len(node) == 2 {
		var field *string
		if err := json.Unmarshal(fieldJSON, &field); err != nil || field == nil {
			return "", errors.New("filter field must be a string")
		}
		delete(node, "field")
		for operator, value := range node {
			return f.predicate(metadataExpression(*field), operator, value)
		}
	}
	if len(node) != 1 {
		return "", errors.New("filter requires one logical operator or a field and one comparison")
	}
	for operator, value := range node {
		switch operator {
		case "not":
			child, err := f.parse(value)
			if err != nil {
				return "", err
			}
			return "(" + child + ") IS NOT TRUE", nil
		case "and", "or":
			var children []json.RawMessage
			if err := json.Unmarshal(value, &children); err != nil || len(children) == 0 {
				return "", fmt.Errorf("%s requires a nonempty array of filters", operator)
			}
			conditions := make([]string, 0, len(children))
			for _, child := range children {
				condition, err := f.parse(child)
				if err != nil {
					return "", err
				}
				conditions = append(conditions, condition)
			}
			return "(" + strings.Join(conditions, " "+strings.ToUpper(operator)+" ") + ")", nil
		default:
			return "", fmt.Errorf("unknown logical filter operator %q", operator)
		}
	}
	return "", errors.New("empty filter expression")
}

func (f *filterSQL) predicate(expr, operator string, raw json.RawMessage) (string, error) {
	switch operator {
	case "exists":
		var exists *bool
		if err := json.Unmarshal(raw, &exists); err != nil || exists == nil {
			return "", errors.New("exists requires a boolean")
		}
		if *exists {
			return expr + " IS NOT NULL", nil
		}
		return expr + " IS NULL", nil
	case "in":
		var values []json.RawMessage
		if err := json.Unmarshal(raw, &values); err != nil || values == nil {
			return "", errors.New("in requires an array of JSON scalars")
		}
		if len(values) == 0 {
			return "0", nil
		}
		for _, value := range values {
			key, err := parseFilterScalar(value)
			if err != nil {
				return "", err
			}
			f.args = append(f.args, key)
		}
		return expr + " IN (" + strings.Repeat("?,", len(values)-1) + "?)", nil
	case "eq", "lt", "lte", "gt", "gte":
		key, err := parseFilterScalar(raw)
		if err != nil {
			return "", err
		}
		if operator == "eq" {
			f.args = append(f.args, key)
			return expr + " = ?", nil
		}
		if key[0] != keyNumber {
			return "", fmt.Errorf("%s requires a JSON number", operator)
		}
		f.args = append(f.args, key)
		switch operator {
		case "lt":
			return numericRange(expr, "<"), nil
		case "lte":
			return numericRange(expr, "<="), nil
		case "gt":
			return numericRange(expr, ">"), nil
		default:
			return numericRange(expr, ">="), nil
		}
	default:
		return "", fmt.Errorf("unknown comparison filter operator %q", operator)
	}
}

func numericRange(expr, operator string) string {
	bound := expr + " < " + blobLiteral([]byte{keyNumber + 1})
	if operator[0] == '<' {
		bound = expr + " >= " + blobLiteral([]byte{keyNumber})
	}
	return "(" + expr + " " + operator + " ? AND " + bound + ")"
}

func parseFilterScalar(raw json.RawMessage) ([]byte, error) {
	if json.Valid(raw) {
		if key := scalarKey(raw); key != nil {
			return key, nil
		}
	}
	return nil, errors.New("expected a JSON scalar")
}
