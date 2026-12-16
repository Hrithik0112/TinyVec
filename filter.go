package tinyvec

import (
	"bytes"
	"database/sql/driver"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"strings"

	"modernc.org/sqlite"
)

// Key prefixes are part of the on-disk metadata index format.
const (
	keyNull byte = iota + 1
	keyFalse
	keyTrue
	keyNumber
	keyString
	keyCompound
)

func init() {
	sqlite.MustRegisterDeterministicScalarFunction("tinyvec_metadata_key", 2,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			var metadata []byte
			switch value := args[0].(type) {
			case []byte:
				metadata = value
			case string:
				metadata = []byte(value)
			}
			metadata = bytes.TrimSpace(metadata)
			if len(metadata) == 0 || metadata[0] != '{' {
				return nil, nil
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(metadata, &fields); err != nil {
				return nil, err
			}
			field, _ := args[1].([]byte)
			if len(field) == 0 {
				return nil, nil
			}
			raw, present := fields[string(field[1:])]
			if !present {
				return nil, nil
			}
			if key := scalarKey(raw); key != nil {
				return key, nil
			}
			return []byte{keyCompound}, nil
		})
}

// The field is a hex literal so the query and its expression index share the
// same SQL expression, including for field names containing punctuation.
func metadataExpression(field string) string {
	// The driver cannot marshal zero-length BLOB arguments to SQL functions.
	return "tinyvec_metadata_key(NULLIF(metadata, X''), " + blobLiteral(append([]byte{1}, field...)) + ")"
}

func blobLiteral(data []byte) string {
	return "X'" + hex.EncodeToString(data) + "'"
}

func scalarKey(raw json.RawMessage) []byte {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil
	}
	switch raw[0] {
	case '[', '{':
		return nil
	case 'n':
		return []byte{keyNull}
	case 'f':
		return []byte{keyFalse}
	case 't':
		return []byte{keyTrue}
	case '"':
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil
		}
		return append([]byte{keyString}, value...)
	default:
		return numberKey(canonicalJSONNumber(json.Number(raw)))
	}
}

// Encode canonical decimals so SQLite can compare them as BLOBs without
// rounding to floats or expanding large exponents into strings of zeros.
func numberKey(number json.Number) []byte {
	if number == "0" {
		return []byte{keyNumber, 1}
	}
	digits, exponentText, _ := strings.Cut(string(number), "e")
	digits, negative := strings.CutPrefix(digits, "-")
	var exponent big.Int
	exponent.SetString(exponentText, 10)
	exponent.Add(&exponent, big.NewInt(int64(len(digits)-1)))
	negativeExponent := exponent.Sign() < 0
	magnitude := exponent.Abs(&exponent).String()
	key := []byte{keyNumber, 2, 1}
	key = binary.BigEndian.AppendUint64(key, uint64(len(magnitude)))
	key = append(key, magnitude...)
	if negativeExponent {
		key[2] = 0
		for i := 3; i < len(key); i++ {
			key[i] = ^key[i]
		}
	}
	key = append(key, digits...)
	key = append(key, 0)
	if negative {
		key[1] = 0
		for i := 2; i < len(key); i++ {
			key[i] = ^key[i]
		}
	}
	return key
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
