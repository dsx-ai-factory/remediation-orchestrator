// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

type dcgmPythonLiteral string

// dcgmRawPythonValue retains JSON token details that ordinary Go decoding
// would discard but the legacy parser exposes in failure messages.
func dcgmRawPythonValue(raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return "", nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("decode DCGM JSON value: %w", err)
	}
	if stringValue, ok := value.(string); ok {
		return stringValue, nil
	}
	if number, ok := value.(json.Number); ok {
		literal, err := pythonJSONNumberRepr(number)
		if err != nil {
			return nil, fmt.Errorf("format DCGM JSON number: %w", err)
		}
		return dcgmPythonLiteral(literal), nil
	}
	decoder = json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	literal, err := pythonReprJSONToken(decoder)
	if err != nil {
		return nil, fmt.Errorf("format JSON as Python value: %w", err)
	}
	return dcgmPythonLiteral(literal), nil
}

// pythonJSONNumberRepr preserves Python's numeric spelling because report
// message stability depends on exponent and integral-float formatting.
func pythonJSONNumberRepr(number json.Number) (string, error) {
	raw := number.String()
	if !strings.ContainsAny(raw, ".eE") {
		integer := new(big.Int)
		if _, ok := integer.SetString(raw, 10); !ok {
			return "", fmt.Errorf("invalid integer %q", raw)
		}
		return integer.String(), nil
	}

	floatValue, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		numberErr, isNumberErr := err.(*strconv.NumError)
		if !isNumberErr || numberErr.Err != strconv.ErrRange {
			return "", fmt.Errorf("parse float %q: %w", raw, err)
		}
	}
	if math.IsInf(floatValue, 1) {
		return "inf", nil
	}
	if math.IsInf(floatValue, -1) {
		return "-inf", nil
	}

	scientific := strconv.FormatFloat(floatValue, 'e', -1, 64)
	exponentIndex := strings.LastIndexByte(scientific, 'e')
	if exponentIndex < 0 {
		return "", fmt.Errorf("format float %q without exponent", raw)
	}
	exponent, err := strconv.Atoi(scientific[exponentIndex+1:])
	if err != nil {
		return "", fmt.Errorf("parse formatted exponent %q: %w", scientific, err)
	}
	if exponent >= -4 && exponent < 16 {
		fixed := strconv.FormatFloat(floatValue, 'f', -1, 64)
		if !strings.Contains(fixed, ".") {
			fixed += ".0"
		}
		return fixed, nil
	}
	return scientific[:exponentIndex] + "e" + fmt.Sprintf("%+03d", exponent), nil
}

// pythonReprJSONToken consumes decoder tokens directly so object order and
// duplicate-key overwrite behavior remain compatible with Python json.loads.
func pythonReprJSONToken(decoder *json.Decoder) (string, error) {
	token, err := decoder.Token()
	if err != nil {
		return "", err
	}
	delimiter, isDelimiter := token.(json.Delim)
	if !isDelimiter {
		if number, ok := token.(json.Number); ok {
			return pythonJSONNumberRepr(number)
		}
		return pythonJSONScalarRepr(token)
	}
	var open, close string
	switch delimiter {
	case '[':
		open, close = "[", "]"
	case '{':
		open, close = "{", "}"
	default:
		return "", fmt.Errorf("unexpected JSON delimiter %q", delimiter)
	}
	parts := []string{}
	objectKeys := []string{}
	objectValues := []string{}
	objectIndexes := map[string]int{}
	for decoder.More() {
		if delimiter == '{' {
			keyToken, keyErr := decoder.Token()
			if keyErr != nil {
				return "", keyErr
			}
			key, ok := keyToken.(string)
			if !ok {
				return "", fmt.Errorf("unexpected JSON object key %T", keyToken)
			}
			value, valueErr := pythonReprJSONToken(decoder)
			if valueErr != nil {
				return "", valueErr
			}
			if index, exists := objectIndexes[key]; exists {
				objectValues[index] = value
			} else {
				objectIndexes[key] = len(objectKeys)
				objectKeys = append(objectKeys, key)
				objectValues = append(objectValues, value)
			}
			continue
		}
		value, valueErr := pythonReprJSONToken(decoder)
		if valueErr != nil {
			return "", valueErr
		}
		parts = append(parts, value)
	}
	if _, err := decoder.Token(); err != nil {
		return "", err
	}
	for index, key := range objectKeys {
		parts = append(parts, pythonStringRepr(key)+": "+objectValues[index])
	}
	return open + strings.Join(parts, ", ") + close, nil
}

// pythonRepr preserves the constructor-like text consumed by existing DCGM
// report readers while keeping summary and result failures distinct.
func (failure dcgmDiagnosticFailure) pythonRepr() (string, error) {
	warnings, err := dcgmPythonValueRepr(failure.warnings)
	if err != nil {
		return "", fmt.Errorf("format DCGM failure warnings: %w", err)
	}
	if failure.summary {
		return fmt.Sprintf(
			"TestSummary(category=%s, name=%s, status=%s, warnings=%s)",
			pythonStringRepr(failure.category), pythonStringRepr(failure.name), pythonStringRepr(failure.status), warnings,
		), nil
	}
	entityGroup, err := dcgmPythonValueRepr(failure.entityGroup)
	if err != nil {
		return "", fmt.Errorf("format DCGM failure entity group: %w", err)
	}
	entityID, err := dcgmPythonValueRepr(failure.entityID)
	if err != nil {
		return "", fmt.Errorf("format DCGM failure entity ID: %w", err)
	}
	info, err := dcgmPythonValueRepr(failure.info)
	if err != nil {
		return "", fmt.Errorf("format DCGM failure info: %w", err)
	}
	return fmt.Sprintf(
		"TestResult(category=%s, name=%s, status=%s, entity_group=%s, entity_id=%s, info=%s, warnings=%s)",
		pythonStringRepr(failure.category), pythonStringRepr(failure.name), pythonStringRepr(failure.status),
		entityGroup, entityID, info, warnings,
	), nil
}

// dcgmPythonValueRepr fails closed on unexpected internal values instead of
// silently inventing a representation that could change diagnostic meaning.
func dcgmPythonValueRepr(value any) (string, error) {
	switch typed := value.(type) {
	case string:
		return pythonStringRepr(typed), nil
	case dcgmPythonLiteral:
		return string(typed), nil
	default:
		return "", fmt.Errorf("unsupported DCGM Python value type %T", value)
	}
}

// pythonJSONScalarRepr uses Python scalar spellings to keep legacy failure
// messages stable after moving classification into Go.
func pythonJSONScalarRepr(value any) (string, error) {
	switch typed := value.(type) {
	case nil:
		return "None", nil
	case string:
		return pythonStringRepr(typed), nil
	case bool:
		if typed {
			return "True", nil
		}
		return "False", nil
	default:
		return "", fmt.Errorf("unsupported JSON scalar type %T", value)
	}
}

// pythonStringRepr follows Python's quote-selection rules so apostrophes and
// quotes do not alter the persisted failure message during the migration.
func pythonStringRepr(value string) string {
	doubleQuoted := pythonControlCharacterEscapes(strconv.Quote(value))
	if strings.Contains(value, "'") && !strings.Contains(value, `"`) {
		return doubleQuoted
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(doubleQuoted, `"`), `"`)
	inner = strings.ReplaceAll(inner, `\"`, `"`)
	inner = strings.ReplaceAll(inner, "'", `\'`)
	return "'" + inner + "'"
}

// pythonControlCharacterEscapes translates Go-specific escapes to Python repr
// spellings so valid control characters do not create message drift.
func pythonControlCharacterEscapes(quoted string) string {
	var result strings.Builder
	for index := 0; index < len(quoted); index++ {
		if quoted[index] != '\\' || index+1 == len(quoted) {
			result.WriteByte(quoted[index])
			continue
		}
		if quoted[index+1] == 'u' && index+6 <= len(quoted) {
			codePoint, err := strconv.ParseUint(quoted[index+2:index+6], 16, 16)
			if err == nil && codePoint >= 0x80 && codePoint <= 0xff {
				fmt.Fprintf(&result, `\x%02x`, codePoint)
				index += 5
				continue
			}
		}
		switch quoted[index+1] {
		case 'a':
			result.WriteString(`\x07`)
		case 'b':
			result.WriteString(`\x08`)
		case 'f':
			result.WriteString(`\x0c`)
		case 'v':
			result.WriteString(`\x0b`)
		default:
			result.WriteByte(quoted[index])
			result.WriteByte(quoted[index+1])
		}
		index++
	}
	return result.String()
}
