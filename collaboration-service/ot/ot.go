// Package ot is server-side operational transformation for plain text. The server picks one
// order for all edits, so an edit only ever has to be moved past edits committed before it.
package ot

import (
	"errors"
	"unicode/utf8"
)

// Op is one insert or one delete. Pos and Delete count Unicode code points.
type Op struct {
	Pos    int    `json:"pos" dynamodbav:"pos"`
	Insert string `json:"insert,omitempty" dynamodbav:"insert,omitempty"`
	Delete int    `json:"delete,omitempty" dynamodbav:"delete,omitempty"`
}

// Validate checks op against the length of the text it was made on.
func Validate(op Op, length int) error {
	if (op.Insert == "") == (op.Delete == 0) || op.Delete < 0 {
		return errors.New("op needs exactly one of insert or delete")
	}
	if op.Pos < 0 || op.Pos > length || op.Delete > length-op.Pos {
		return errors.New("op is outside the document")
	}
	return nil
}

// Edit is the ops one author committed as one version, in the order they apply.
type Edit struct {
	Author string
	Ops    []Op
}

// transform moves op past c; both were made against the same text and c was committed first.
// Between two inserts at one position, opFirst says whether op's text ends up in front. A delete
// that spans c's insert splits in two, returned highest position first.
func transform(op, c Op, opFirst bool) []Op {
	if n := utf8.RuneCountInString(c.Insert); n > 0 {
		switch {
		case c.Pos < op.Pos || c.Pos == op.Pos && !(opFirst && op.Insert != ""):
			op.Pos += n
		case op.Delete > 0 && c.Pos < op.Pos+op.Delete:
			return []Op{{Pos: c.Pos + n, Delete: op.Pos + op.Delete - c.Pos}, {Pos: op.Pos, Delete: c.Pos - op.Pos}}
		}
		return []Op{op}
	}
	before := max(0, min(c.Delete, op.Pos-c.Pos)) // characters c removed in front of op
	if op.Delete > 0 {
		op.Delete -= max(0, min(op.Pos+op.Delete, c.Pos+c.Delete)-max(op.Pos, c.Pos))
		if op.Delete == 0 {
			return nil
		}
	}
	op.Pos -= before
	return []Op{op}
}

// Rebase moves op past every edit committed since its base. The result applies in order.
//
// Ties between inserts go to the lower author string, not to whoever committed first. With one fixed
// order between two writers, words typed at the same spot stay whole instead of interleaving.
func Rebase(op Op, author string, since []Edit) []Op {
	pieces := []Op{op} // independent of each other: highest position first, never overlapping
	for _, e := range since {
		for _, c := range e.Ops {
			var next []Op
			for _, p := range pieces {
				next = append(next, transform(p, c, author < e.Author)...)
			}
			pieces = next
		}
	}
	return pieces
}

// Apply runs ops in order.
func Apply(text string, ops []Op) (string, error) {
	r := []rune(text)
	for _, op := range ops {
		if err := Validate(op, len(r)); err != nil {
			return "", err
		}
		tail := append([]rune(op.Insert), r[op.Pos+op.Delete:]...)
		r = append(r[:op.Pos:op.Pos], tail...)
	}
	return string(r), nil
}
