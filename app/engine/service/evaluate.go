package service

import (
	"maps"
	"slices"
	"strings"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

type pair struct{ left, right float64 }

type comparison func(current, previous pair, hasPrevious bool) bool

const (
	opGT           = "gt"
	opGTE          = "gte"
	opLT           = "lt"
	opLTE          = "lte"
	opCrossesAbove = "crosses_above"
	opCrossesBelow = "crosses_below"
)

var operators = map[string]comparison{
	opGT:           func(now, _ pair, _ bool) bool { return now.left > now.right },
	opGTE:          func(now, _ pair, _ bool) bool { return now.left >= now.right },
	opLT:           func(now, _ pair, _ bool) bool { return now.left < now.right },
	opLTE:          func(now, _ pair, _ bool) bool { return now.left <= now.right },
	opCrossesAbove: func(now, prev pair, ok bool) bool { return ok && prev.left <= prev.right && now.left > now.right },
	opCrossesBelow: func(now, prev pair, ok bool) bool { return ok && prev.left >= prev.right && now.left < now.right },
}

var operatorNames = strings.Join(slices.Sorted(maps.Keys(operators)), choiceSeparator)

type expression struct {
	group       string
	children    []*expression
	left, right operand
	compare     comparison
}

type operand struct {
	path    string
	resolve func(price float64) float64
}

func (e *expression) values(price float64) pair {
	return pair{e.left.resolve(price), e.right.resolve(price)}
}

func (e *expression) match(price float64, last *engine.Tick) bool {
	if e.group != "" {
		all := e.group == groupAll
		for _, child := range e.children {
			if child.match(price, last) != all {
				return !all
			}
		}
		return all
	}
	var previous pair
	if last != nil {
		previous = e.values(last.Price)
	}
	return e.compare(e.values(price), previous, last != nil)
}

// Walk every branch, including those skipped during evaluation. Build the map
// only on a firing so normal observations allocate no operand snapshots.
func (e *expression) snapshot(price float64, values map[string]any) {
	if e.group != "" {
		for _, child := range e.children {
			child.snapshot(price, values)
		}
		return
	}
	p := e.values(price)
	values[e.left.path] = p.left
	values[e.right.path] = p.right
}
