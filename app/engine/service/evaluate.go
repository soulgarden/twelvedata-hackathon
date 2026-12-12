package service

import (
	"maps"
	"math"
	"slices"
	"strings"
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

// An observation contains all inputs for one tick or closed session. Keeping
// the whole predecessor makes crossings independent of short-circuit order.
type observation struct {
	price      float64
	indicators map[string]float64
	fields     map[string]float64
}

type resolver func(observation) (float64, bool)

func finiteAt(values map[string]float64, path string) (float64, bool) {
	value, ok := values[path]
	return value, ok && !math.IsNaN(value) && !math.IsInf(value, 0)
}

type operand struct {
	path    string
	resolve resolver
}

func (e *expression) values(obs observation) (pair, bool) {
	left, hasLeft := e.left.resolve(obs)
	right, hasRight := e.right.resolve(obs)
	return pair{left, right}, hasLeft && hasRight
}

func (e *expression) match(now observation, last *observation) bool {
	if e.group != "" {
		all := e.group == groupAll
		for _, child := range e.children {
			if child.match(now, last) != all {
				return !all
			}
		}
		return all
	}
	current, ok := e.values(now)
	if !ok {
		return false
	}
	var previous pair
	var hasPrevious bool
	if last != nil {
		previous, hasPrevious = e.values(*last)
	}
	return e.compare(current, previous, hasPrevious)
}

// Walk even short-circuited branches. Missing operands keep their paths
// and encode as JSON null, distinct from a measured zero.
func (e *expression) snapshot(obs observation) map[string]any {
	values := make(map[string]any)
	e.collect(obs, values)
	return values
}

func (e *expression) collect(obs observation, values map[string]any) {
	if e.group != "" {
		for _, child := range e.children {
			child.collect(obs, values)
		}
		return
	}
	for _, op := range [...]operand{e.left, e.right} {
		if value, ok := op.resolve(obs); ok {
			values[op.path] = value
		} else {
			values[op.path] = nil
		}
	}
}
