package controller

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/go-json-experiment/json/jsontext"

	"github.com/soulgarden/twelvedata-hackathon/app/engine/internal/jsonnumber"
)

// jsontext checks syntax, UTF-8 and duplicate decoded keys at every depth.
// Normalize long numbers for the schema validator and tick binder, which
// would otherwise parse the same decimal inaccurately via encoding/json.
func normalizeJSON(raw []byte, maxDepth int) ([]byte, error) {
	const (
		invalidScalar = "%s: %s"
		tooDeep       = "%s: JSON nesting exceeds %d levels at byte %d"
		nullValue     = "null is not allowed"
		nullCharacter = "null character in string"
		numberRange   = "number outside float64 range"
	)
	d := jsontext.NewDecoder(bytes.NewReader(raw))
	scalarError := func(reason string) error {
		path := fieldPath(slices.Collect(d.StackPointer().Tokens()))
		return fmt.Errorf(invalidScalar, path, reason)
	}
	var normalized []byte
	start := 0
	for {
		token, err := d.ReadToken()
		if err != nil {
			return nil, syntaxError(err)
		}
		if d.StackDepth() > maxDepth {
			// Report the root field and byte offset instead of echoing thousands of path segments.
			path := slices.Collect(d.StackPointer().Tokens())
			return nil, fmt.Errorf(tooDeep, path[0], maxDepth, d.InputOffset())
		}
		switch token.Kind() {
		case 'n':
			return nil, scalarError(nullValue)
		case '"':
			if strings.ContainsRune(token.String(), 0) {
				return nil, scalarError(nullCharacter)
			}
		case '0':
			text := token.String()
			n, ok := jsonnumber.Float64(text)
			if !ok {
				return nil, scalarError(numberRange)
			}
			if len(text) > jsonnumber.LongThreshold {
				if normalized == nil {
					normalized = make([]byte, 0, len(raw))
				}
				end := int(d.InputOffset())
				normalized = append(normalized, raw[start:end-len(text)]...)
				normalized = strconv.AppendFloat(normalized, n, 'g', -1, 64)
				start = end
			}
		}
		if d.StackDepth() == 0 {
			break
		}
	}
	if normalized == nil {
		return raw, nil
	}
	return append(normalized, raw[start:]...), nil
}

func syntaxError(err error) error {
	const (
		duplicate = "%s: duplicate key"
		malformed = "%s: malformed JSON at byte %d"
	)
	problem, ok := errors.AsType[*jsontext.SyntacticError](err)
	if !ok {
		return errors.New(invalidJSON)
	}
	path := fieldPath(slices.Collect(problem.JSONPointer.Tokens()))
	if errors.Is(err, jsontext.ErrDuplicateName) {
		return fmt.Errorf(duplicate, path)
	}
	return fmt.Errorf(malformed, path, problem.ByteOffset)
}

func fieldPath(parts []string) string {
	const (
		body  = "body"
		index = "[%s]"
	)
	if len(parts) == 0 {
		return body
	}
	var path strings.Builder
	for i, part := range parts {
		if _, err := strconv.ParseUint(part, 10, 64); err == nil {
			fmt.Fprintf(&path, index, part)
			continue
		}
		if i > 0 {
			path.WriteByte('.')
		}
		path.WriteString(part)
	}
	return path.String()
}
