// Package rule parses and evaluates the `where` expressions a target uses to
// say what it accepts.
//
// The language is deliberately tiny, and the reason is in spec.md §5: rules
// exist so that "everything not_recoverable_offline under 5G" does not require
// hand-labelling four hundred things. That is the whole job. It is not an
// embedded scripting language, and anything it cannot express is a label.
//
//	recoverability == not_recoverable_offline && size < 5G
//	bootstrap_role == essential || kind == iso
//	class == critical_assets && size > 100M && recoverability != fully_recoverable_offline
//	"bootstrap" in labels
//
// A rule that will not parse is an ERROR, raised when the marker is read.
// The alternative — treating it as false — is the worst possible behaviour: a
// medium would quietly accept nothing, look configured, and be discovered empty
// on the day it was needed.
package rule

import (
	"fmt"
	"strings"
)

// Item is what a rule can ask about. An interface rather than model.Item so
// that this package sits below the model and can be tested on its own.
type Item interface {
	Field(name string) (Value, bool)
}

// Kind of value a field yields.
type kind int

const (
	kindString kind = iota
	kindNumber
	kindSet
)

// Value is one field's value: a string, a number, or a set of strings.
type Value struct {
	k kind
	s string
	n int64
	// rank orders the enum scales — recoverability and bootstrap_role are
	// ranked, not merely named, and `recoverability >= source_available…` is
	// the natural way to say "this or worse".
	rank    int
	hasRank bool
	set     []string
}

func String(s string) Value        { return Value{k: kindString, s: s} }
func Number(n int64) Value         { return Value{k: kindNumber, n: n} }
func Set(items []string) Value     { return Value{k: kindSet, set: items} }
func Ranked(s string, r int) Value { return Value{k: kindString, s: s, rank: r, hasRank: true} }

// Rule is a parsed expression.
type Rule struct {
	src  string
	root node
}

// Source returns the text the rule was parsed from, for reporting.
func (r Rule) Source() string { return r.src }

// Match evaluates the rule against an item.
func (r Rule) Match(it Item) bool {
	if r.root == nil {
		return false
	}
	return r.root.eval(it)
}

// Empty reports whether there is no rule at all, which is different from a rule
// that matches nothing.
func (r Rule) Empty() bool { return r.root == nil }

// Parse compiles a where expression. An empty string is a valid empty rule.
func Parse(src string) (Rule, error) {
	if strings.TrimSpace(src) == "" {
		return Rule{}, nil
	}
	toks, err := lex(src)
	if err != nil {
		return Rule{}, fmt.Errorf("where %q: %w", src, err)
	}
	p := &parser{toks: toks, src: src}
	n, err := p.parseOr()
	if err != nil {
		return Rule{}, fmt.Errorf("where %q: %w", src, err)
	}
	if !p.done() {
		return Rule{}, fmt.Errorf("where %q: unexpected %q after the end of the expression",
			src, p.peek().text)
	}
	return Rule{src: src, root: n}, nil
}

// Fields are the names a rule may mention. Anything else is a typo, and a typo
// that silently matched nothing would be indistinguishable from a rule that
// works — on a medium nobody checks until they need it.
var Fields = []string{
	"recoverability", "bootstrap_role", "kind", "class", "storage_class",
	"size", "name", "group", "priority", "labels",
}

func knownField(name string) bool {
	for _, f := range Fields {
		if f == name {
			return true
		}
	}
	return false
}

type node interface{ eval(Item) bool }

type andNode struct{ l, r node }
type orNode struct{ l, r node }
type notNode struct{ n node }

func (n andNode) eval(it Item) bool { return n.l.eval(it) && n.r.eval(it) }
func (n orNode) eval(it Item) bool  { return n.l.eval(it) || n.r.eval(it) }
func (n notNode) eval(it Item) bool { return !n.n.eval(it) }

type cmpNode struct {
	field string
	op    string
	lit   Value
}

func (n cmpNode) eval(it Item) bool {
	got, ok := it.Field(n.field)
	if !ok {
		return false
	}
	switch n.op {
	case "==":
		return equal(got, n.lit)
	case "!=":
		return !equal(got, n.lit)
	}
	// Ordered comparison. Numbers compare as numbers; ranked enums compare by
	// rank; everything else compares lexically, which is at least predictable.
	var l, r int64
	switch {
	case got.k == kindNumber:
		l, r = got.n, n.lit.n
	case got.hasRank && n.lit.hasRank:
		l, r = int64(got.rank), int64(n.lit.rank)
	default:
		c := strings.Compare(got.s, n.lit.s)
		l, r = int64(c), 0
	}
	switch n.op {
	case "<":
		return l < r
	case "<=":
		return l <= r
	case ">":
		return l > r
	case ">=":
		return l >= r
	}
	return false
}

func equal(got, want Value) bool {
	if got.k == kindSet {
		for _, s := range got.set {
			if s == want.s {
				return true
			}
		}
		return false
	}
	if got.k == kindNumber || want.k == kindNumber {
		return got.n == want.n
	}
	return got.s == want.s
}

// inNode is `"label" in labels`, the readable spelling for set membership.
type inNode struct {
	lit   string
	field string
}

func (n inNode) eval(it Item) bool {
	got, ok := it.Field(n.field)
	if !ok {
		return false
	}
	if got.k != kindSet {
		return got.s == n.lit
	}
	for _, s := range got.set {
		if s == n.lit {
			return true
		}
	}
	return false
}
