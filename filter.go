package tinyvec

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
)

type metadataFilter map[string]any

func compileMetadataFilter(where map[string]json.RawMessage) (metadataFilter, error) {
	if len(where) == 0 {
		return nil, nil
	}
	filter := make(metadataFilter, len(where))
	for key, raw := range where {
		if !json.Valid(raw) {
			return nil, fmt.Errorf("metadata filter for %q must be valid JSON", key)
		}
		value, ok := metadataScalar(raw)
		if !ok {
			return nil, fmt.Errorf("metadata filter for %q must be a JSON scalar", key)
		}
		filter[key] = value
	}
	return filter, nil
}

func (filter metadataFilter) matches(metadata []byte) bool {
	if len(filter) == 0 {
		return true
	}
	metadata = bytes.TrimSpace(metadata)
	if len(metadata) == 0 || metadata[0] != '{' {
		return false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(metadata, &fields); err != nil {
		return false
	}
	for key, want := range filter {
		value, ok := metadataScalar(fields[key])
		if !ok || value != want {
			return false
		}
	}
	return true
}

func metadataScalar(raw json.RawMessage) (any, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] == '[' || raw[0] == '{' {
		return nil, false
	}
	switch raw[0] {
	case '"':
		var value string
		err := json.Unmarshal(raw, &value)
		return value, err == nil
	case 't':
		return true, true
	case 'f':
		return false, true
	case 'n':
		return nil, true
	default:
		return canonicalJSONNumber(json.Number(raw)), true
	}
}

// Compare decimals exactly by retaining their digits and adjusting the exponent.
func canonicalJSONNumber(number json.Number) json.Number {
	mantissa := string(number)
	var exponent big.Int
	if i := strings.IndexAny(mantissa, "eE"); i >= 0 {
		exponent.SetString(mantissa[i+1:], 10)
		mantissa = mantissa[:i]
	}
	unsigned, negative := strings.CutPrefix(mantissa, "-")
	integer, fraction, _ := strings.Cut(unsigned, ".")
	digits := strings.TrimLeft(integer+fraction, "0")
	if digits == "" {
		return "0"
	}
	significand := strings.TrimRight(digits, "0")
	exponent.Add(&exponent, big.NewInt(int64(len(digits)-len(significand)-len(fraction))))
	if negative {
		significand = "-" + significand
	}
	return json.Number(significand + "e" + exponent.String())
}
