package service

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

const (
	keyCondition  = "condition"
	keyNews       = "news"
	groupAll      = "all"
	groupAny      = "any"
	keyLeft       = "left"
	keyOp         = "op"
	keyRight      = "right"
	keyPrice      = "price"
	keyValue      = "value"
	keyField      = "field"
	keyIndicator  = "indicator"
	pathSeparator = "."
	childPath     = ".%s[%d]"
	intervalPath  = pathSeparator + keyIndicator + pathSeparator + keyInterval

	nonemptyTag    = "min=1"
	onePropertyTag = "len=1"
	emptyObjectTag = "required,len=0"
)

// Stored rules can predate today's indicator catalog or field restrictions.
// Isolate those inputs without masking malformed conditions.
type unsupportedInputError struct{ error }

func (e unsupportedInputError) Unwrap() error { return e.error }

type condition struct {
	root            *expression
	news            bool
	price           bool
	fields          map[string]engine.FieldRequest
	indicators      map[string]engine.IndicatorRequest
	daily, intraday string // First dependency paths selecting each clock.
}

func (c *condition) priceOnly() bool {
	return c.price && c.daily == "" && c.intraday == ""
}

const (
	reasonCondition = "condition: expected a JSON object with finite numbers"
	reasonNews      = "condition.news: use only an empty object as the entire rule condition"
	reasonMixed     = "%s: cannot mix daily data with %s in the same rule"
	reasonNoClock   = "condition: include a price, indicator or field to select an evaluation context"
)

func compile(raw json.RawMessage) (*condition, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var obj map[string]any
	if err := decoder.Decode(&obj); err != nil || obj == nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		return nil, invalid(reasonCondition)
	}
	if news, ok := obj[keyNews]; ok {
		if len(obj) != 1 || !emptyObject(news) {
			return nil, invalid(reasonNews)
		}
		return &condition{news: true}, nil
	}
	var c condition
	root, err := c.parse(obj, []byte(keyCondition))
	if err != nil {
		return nil, err
	}
	switch {
	case c.daily != "" && c.intraday != "":
		return nil, invalid(reasonMixed, c.daily, c.intraday)
	case !c.price && c.daily == "" && c.intraday == "":
		return nil, invalid(reasonNoClock)
	default:
		c.root = root
		return &c, nil
	}
}

func emptyObject(v any) bool {
	m, _ := v.(map[string]any)
	return validate.Var(m, emptyObjectTag) == nil
}

const (
	reasonNode               = "%s: expected all, any or a comparison"
	reasonMixedGroup         = "%s.%s: cannot combine a group with other properties"
	reasonEmptyGroup         = "%s.%s: expected a nonempty array"
	reasonNestedNews         = "%s.news: news is allowed only as the entire rule condition"
	reasonUnexpectedProperty = "%s.%s: unknown property, expected left, op and right"
	reasonOperator           = "%s.op: expected one of %s, got %q"
)

func (c *condition) parse(input any, path []byte) (*expression, error) {
	obj, _ := input.(map[string]any)
	if validate.Var(obj, nonemptyTag) != nil {
		return nil, invalid(reasonNode, path)
	}
	for _, group := range []string{groupAll, groupAny} {
		if raw, exists := obj[group]; exists {
			if len(obj) != 1 {
				return nil, invalid(reasonMixedGroup, path, group)
			}
			return c.parseGroup(raw, path, group)
		}
	}
	for key := range obj {
		switch key {
		case keyLeft, keyOp, keyRight:
		case keyNews:
			return nil, invalid(reasonNestedNews, path)
		default:
			return nil, invalid(reasonUnexpectedProperty, path, key)
		}
	}
	left, err := c.operand(obj[keyLeft], string(path)+pathSeparator+keyLeft)
	if err != nil {
		return nil, err
	}
	op, _ := obj[keyOp].(string)
	compare := operators[op]
	if compare == nil {
		return nil, invalid(reasonOperator, path, operatorNames, op)
	}
	right, err := c.operand(obj[keyRight], string(path)+pathSeparator+keyRight)
	if err != nil {
		return nil, err
	}
	return &expression{left: left, right: right, compare: compare}, nil
}

func (c *condition) parseGroup(raw any, path []byte, group string) (*expression, error) {
	items, _ := raw.([]any)
	if validate.Var(items, nonemptyTag) != nil {
		return nil, invalid(reasonEmptyGroup, path, group)
	}
	expr := &expression{group: group, children: make([]*expression, len(items))}
	for i, item := range items {
		child, err := c.parse(item, fmt.Appendf(path, childPath, group, i))
		if err != nil {
			return nil, err
		}
		expr.children[i] = child
	}
	return expr, nil
}

const (
	reasonOperand        = "%s: expected exactly one of price, value, indicator or field"
	reasonUnknownOperand = "%s.%s: unknown operand, expected price, value, indicator or field"
	reasonPrice          = "%s.price: expected an empty object"
	reasonValue          = "%s.value: expected a finite number"
	reasonField          = "%s.field: use a financial endpoint.path with nonempty segments and unsigned indices without leading zeros"
)

func (c *condition) operand(input any, path string) (operand, error) {
	obj, _ := input.(map[string]any)
	if validate.Var(obj, onePropertyTag) != nil {
		return operand{}, invalid(reasonOperand, path)
	}
	op := operand{path: path}
	for key, raw := range obj {
		switch key {
		case keyPrice:
			if !emptyObject(raw) {
				return operand{}, invalid(reasonPrice, path)
			}
			c.price = true
			op.resolve = func(obs observation) (float64, bool) { return obs.price, true }
		case keyValue:
			value, ok := finiteValue(raw)
			if !ok {
				return operand{}, invalid(reasonValue, path)
			}
			op.resolve = func(observation) (float64, bool) { return value, true }
		case keyField:
			field, ok := raw.(string)
			if !ok {
				return operand{}, invalid(reasonField, path)
			}
			request, ok := engine.ParseField(field)
			if !ok {
				return operand{}, unsupportedInputError{invalid(reasonField, path)}
			}
			if c.fields == nil {
				c.fields = make(map[string]engine.FieldRequest)
			}
			c.fields[path] = request
			c.daily = cmp.Or(c.daily, path+pathSeparator+keyField)
			op.resolve = func(obs observation) (float64, bool) { return finiteAt(obs.fields, path) }
		case keyIndicator:
			request, interval, err := parseIndicator(raw, path+pathSeparator+keyIndicator)
			if err != nil {
				return operand{}, err
			}
			if c.indicators == nil {
				c.indicators = make(map[string]engine.IndicatorRequest)
			}
			c.indicators[path] = request
			op.resolve = func(obs observation) (float64, bool) { return finiteAt(obs.indicators, path) }
			if interval == intervalDaily {
				c.daily = cmp.Or(c.daily, path+intervalPath)
			} else {
				c.intraday = cmp.Or(c.intraday, path+intervalPath)
			}
		default:
			return operand{}, invalid(reasonUnknownOperand, path, key)
		}
	}
	return op, nil
}
