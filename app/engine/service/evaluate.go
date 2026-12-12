package service

import "github.com/soulgarden/twelvedata-hackathon/app/engine"

type pair struct{ left, right float64 }

type comparison func(current, previous pair, hasPrevious bool) bool

var operators = map[string]comparison{
	"gt":            func(now, _ pair, _ bool) bool { return now.left > now.right },
	"gte":           func(now, _ pair, _ bool) bool { return now.left >= now.right },
	"lt":            func(now, _ pair, _ bool) bool { return now.left < now.right },
	"lte":           func(now, _ pair, _ bool) bool { return now.left <= now.right },
	"crosses_above": func(now, prev pair, ok bool) bool { return ok && prev.left <= prev.right && now.left > now.right },
	"crosses_below": func(now, prev pair, ok bool) bool { return ok && prev.left >= prev.right && now.left < now.right },
}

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
		all := e.group == "all"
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
