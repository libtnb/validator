package validator

import (
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/libtnb/validator/internal/dsl"
)

// This file holds the per-Validator caches. memoCache memoises compiled
// expressions, dive splits and rules-map plans by string key with lock-free
// reads. A caller's rules map is resolved through two levels: rulesPlans is
// keyed by the map's pointer and content-verified on every hit, because a
// map may be mutated between calls, and contentPlans is keyed by canonical
// content so equal maps share one plan. Every cache is cleared, not evicted,
// at maxExprCache entries.

// maxExprCache caps entries per cache to bound memory.
const maxExprCache = 10000

// memoCache memoises build results by key. Reads are lock-free; builds are
// serialised so concurrent misses on one key build once. Inserts are O(1), so
// a stream of distinct keys (rules assembled from request data) costs one
// build each instead of a copy of the whole table. At maxExprCache entries the
// cache is cleared rather than evicted piecemeal: recompiling a static rule
// after a rare clear is cheaper than tracking recency on every read.
type memoCache[V any] struct {
	mu sync.Mutex // serialises builds and guards n
	m  sync.Map   // string -> V
	n  int
}

func (c *memoCache[V]) load(key string) (V, bool) {
	v, ok := c.m.Load(key)
	if !ok {
		var zero V
		return zero, false
	}
	return v.(V), true
}

// getOrBuild builds once on a miss; errors aren't cached.
func (c *memoCache[V]) getOrBuild(key string, build func() (V, error)) (V, error) {
	if v, ok := c.load(key); ok {
		return v, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if v, ok := c.load(key); ok {
		return v, nil
	}
	v, err := build()
	if err != nil {
		return v, err
	}
	if c.n >= maxExprCache {
		c.m.Clear()
		c.n = 0
	}
	c.m.Store(key, v)
	c.n++
	return v, nil
}

// len reports the number of memoised entries.
func (c *memoCache[V]) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

// diveSplit partitions a field expression on a top-level dive.
type diveSplit struct {
	container, element string
	hasDive, nested    bool
	err                error
}

// mapPlan precompiles a rules-map validation. rules is a shared read-only snapshot.
type mapPlan struct {
	rules map[string]string
	plan  []compiledField
}

func (mp *mapPlan) matches(rules map[string]string) bool {
	if len(rules) != len(mp.rules) {
		return false
	}
	for k, v := range rules {
		if pv, ok := mp.rules[k]; !ok || pv != v {
			return false
		}
	}
	return true
}

// rulesPlan resolves the precompiled plan for a caller rules map. L1 is keyed
// by map pointer but content-verified on every hit; L2 deduplicates by canonical
// content.
func (v *Validator) rulesPlan(rules map[string]string) *mapPlan {
	key := reflect.ValueOf(rules).Pointer()
	c, hadPtr := v.rulesPlans.Load(key)
	if hadPtr {
		mp := c.(*mapPlan)
		if mp.matches(rules) {
			return mp
		}
	}
	var built bool
	mp, _ := v.contentPlans.getOrBuild(contentKeyOf(rules), func() (*mapPlan, error) {
		built = true
		return v.buildMapPlan(rules), nil
	})
	if hadPtr || built {
		if v.rulesPlanCount.Add(1) > maxExprCache {
			v.rulesPlans.Clear()
			v.rulesPlanCount.Store(1)
		}
		v.rulesPlans.Store(key, mp)
	}
	return mp
}

func (v *Validator) varPlan(rule string) *mapPlan {
	mp, _ := v.varPlans.getOrBuild(rule, func() (*mapPlan, error) {
		return v.buildMapPlan(map[string]string{varFieldName: rule}), nil
	})
	return mp
}

func (v *Validator) buildMapPlan(rules map[string]string) *mapPlan {
	mp := &mapPlan{rules: copyStrMap(rules)}
	mp.plan = make([]compiledField, 0, len(rules))
	for name, expr := range rules {
		if strings.TrimSpace(expr) == "" { // no-op
			continue
		}
		mp.plan = append(mp.plan, v.buildCompiledField(name, expr))
	}
	sort.Slice(mp.plan, func(i, j int) bool { return mp.plan[i].name < mp.plan[j].name })
	return mp
}

func (v *Validator) compile(expr string) (*compiled, error) {
	return v.exprCache.getOrBuild(strings.TrimSpace(expr), func() (*compiled, error) {
		node, err := dsl.Parse(expr, v.isRawArg)
		if err != nil {
			return nil, err
		}
		return compile(node, v.resolver())
	})
}

func (v *Validator) splitDive(expr string) diveSplit {
	ds, _ := v.diveCache.getOrBuild(expr, func() (diveSplit, error) {
		container, element, hasDive, err := dsl.SplitDive(expr, v.isRawArg)
		ds := diveSplit{container: container, element: element, hasDive: hasDive, err: err}
		if hasDive {
			ds.nested = dsl.ContainsDiveToken(element, v.isRawArg)
		}
		return ds, nil
	})
	return ds
}

func (v *Validator) resolver() resolver {
	return func(sig string) (Rule, FallibleRule, bool) {
		if er, ok := v.registry.fallibleRule(sig); ok {
			return nil, er, true
		}
		if r, ok := v.registry.rule(sig); ok {
			return r, nil, true
		}
		return nil, nil, false
	}
}

// isRawArg lets a registered rule opt into raw arguments (one argument,
// commas literal) through an IsRawArg method; unknown names use the DSL default.
func (v *Validator) isRawArg(name string) bool {
	type rawArger interface{ IsRawArg() bool }
	if er, ok := v.registry.fallibleRule(name); ok {
		if ra, ok := er.(rawArger); ok {
			return ra.IsRawArg()
		}
	} else if r, ok := v.registry.rule(name); ok {
		if ra, ok := r.(rawArger); ok {
			return ra.IsRawArg()
		}
	}
	return dsl.DefaultIsRawArg(name)
}

// contentKeyOf canonicalizes a rules map (name-sorted, length-prefixed:
// injective, so distinct contents can never collide).
func contentKeyOf(rules map[string]string) string {
	names := make([]string, 0, len(rules))
	var size int
	for k, v := range rules {
		names = append(names, k)
		size += len(k) + len(v) + 16
	}
	slices.Sort(names)
	var b strings.Builder
	b.Grow(size)
	for _, k := range names {
		v := rules[k]
		b.WriteString(strconv.Itoa(len(k)))
		b.WriteByte(':')
		b.WriteString(k)
		b.WriteString(strconv.Itoa(len(v)))
		b.WriteByte(':')
		b.WriteString(v)
	}
	return b.String()
}
