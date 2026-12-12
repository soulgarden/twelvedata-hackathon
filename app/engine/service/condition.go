package service

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

type condition struct {
	root            *expression // Executable only when every operand resolves from prices and constants.
	news            bool
	price           bool
	daily, intraday string // paths of the first operands selecting each clock
}

func compile(raw json.RawMessage) (*condition, error) {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, invalid("condition: expected a JSON object with finite numbers")
	}
	if news, ok := obj["news"]; ok {
		if len(obj) != 1 || !emptyObject(news) {
			return nil, invalid("condition.news: use only an empty object as the entire rule condition")
		}
		return &condition{news: true}, nil
	}
	var c condition
	root, err := c.parse(obj, []byte("condition"))
	if err != nil {
		return nil, err
	}
	if c.daily != "" && c.intraday != "" {
		return nil, invalid("%s: cannot mix daily data with %s in the same rule", c.daily, c.intraday)
	}
	if c.daily == "" && c.intraday == "" {
		if !c.price {
			return nil, invalid("condition: include a price, indicator or field to select an evaluation context")
		}
		c.root = root
	}
	return &c, nil
}

func emptyObject(v any) bool {
	m, ok := v.(map[string]any)
	return ok && len(m) == 0
}

func (c *condition) parse(input any, path []byte) (*expression, error) {
	obj, ok := input.(map[string]any)
	if !ok || len(obj) == 0 {
		return nil, invalid("%s: expected all, any or a comparison", path)
	}
	for _, group := range []string{"all", "any"} {
		raw, exists := obj[group]
		if !exists {
			continue
		}
		items, ok := raw.([]any)
		if !ok || len(items) == 0 {
			return nil, invalid("%s.%s: expected a nonempty array", path, group)
		}
		if len(obj) != 1 {
			return nil, invalid("%s.%s: cannot combine a group with other properties", path, group)
		}
		expr := &expression{group: group, children: make([]*expression, len(items))}
		for i, item := range items {
			child, err := c.parse(item, fmt.Appendf(path, ".%s[%d]", group, i))
			if err != nil {
				return nil, err
			}
			expr.children[i] = child
		}
		return expr, nil
	}
	for key := range obj {
		switch key {
		case "left", "op", "right":
		case "news":
			return nil, invalid("%s.news: news is allowed only as the entire rule condition", path)
		default:
			return nil, invalid("%s.%s: unknown property, expected left, op and right", path, key)
		}
	}
	left, err := c.operand(obj["left"], string(path)+".left")
	if err != nil {
		return nil, err
	}
	op, _ := obj["op"].(string)
	compare := operators[op]
	if compare == nil {
		return nil, invalid("%s.op: expected gt, gte, lt, lte, crosses_above or crosses_below, got %q", path, op)
	}
	right, err := c.operand(obj["right"], string(path)+".right")
	if err != nil {
		return nil, err
	}
	return &expression{left: left, right: right, compare: compare}, nil
}

var (
	identifier   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)
	invalidIndex = regexp.MustCompile(`^(?:0[0-9]+|[-+][0-9]+)$`)
)

func validField(field string) bool {
	name, suffix, ok := strings.Cut(field, ".")
	if !ok || !identifier.MatchString(name) {
		return false
	}
	for segment := range strings.SplitSeq(suffix, ".") {
		if strings.TrimSpace(segment) == "" || invalidIndex.MatchString(segment) {
			return false
		}
	}
	return true
}

func (c *condition) operand(input any, path string) (operand, error) {
	obj, ok := input.(map[string]any)
	if !ok || len(obj) != 1 {
		return operand{}, invalid("%s: expected exactly one of price, value, indicator or field", path)
	}
	op := operand{path: path}
	for key, raw := range obj {
		switch key {
		case "price":
			if !emptyObject(raw) {
				return operand{}, invalid("%s.price: expected an empty object", path)
			}
			c.price = true
			op.resolve = func(price float64) float64 { return price }
		case "value":
			value, ok := raw.(float64)
			if !ok {
				return operand{}, invalid("%s.value: expected a finite number", path)
			}
			op.resolve = func(float64) float64 { return value }
		case "field":
			field, _ := raw.(string)
			if !validField(field) {
				return operand{}, invalid("%s.field: expected endpoint.path with nonempty segments and unsigned indices without leading zeros", path)
			}
			if c.daily == "" {
				c.daily = path + ".field"
			}
		case "indicator":
			interval, err := validateIndicator(raw, path+".indicator")
			if err != nil {
				return operand{}, err
			}
			if interval == "1day" {
				if c.daily == "" {
					c.daily = path + ".indicator.interval"
				}
			} else if c.intraday == "" {
				c.intraday = path + ".indicator.interval"
			}
		default:
			return operand{}, invalid("%s.%s: unknown operand, expected price, value, indicator or field", path, key)
		}
	}
	return op, nil
}
