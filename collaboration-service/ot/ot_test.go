package ot

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

const alphabet = "abcdefgh é世🙂"

func randOp(r *rand.Rand, length int, ins string) Op {
	if length == 0 || r.Intn(2) == 0 {
		return Op{Pos: r.Intn(length + 1), Insert: ins}
	}
	p := r.Intn(length)
	return Op{Pos: p, Delete: 1 + r.Intn(length-p)}
}

func randText(r *rand.Rand) string {
	a := []rune(alphabet)
	out := make([]rune, r.Intn(12))
	for i := range out {
		out[i] = a[r.Intn(len(a))]
	}
	return string(out)
}

func apply(t *testing.T, s string, ops []Op) string {
	t.Helper()
	out, err := Apply(s, ops)
	if err != nil {
		t.Fatalf("apply %q %+v: %v", s, ops, err)
	}
	return out
}

// Two edits by two people from the same text give the same result in either commit order.
func TestPairsConverge(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 200000; i++ {
		s := randText(r)
		n := len([]rune(s))
		a, b := randOp(r, n, "A1"), randOp(r, n, "B2")
		ab := apply(t, apply(t, s, []Op{a}), Rebase(b, "bob", []Edit{{"al", []Op{a}}}))
		ba := apply(t, apply(t, s, []Op{b}), Rebase(a, "al", []Edit{{"bob", []Op{b}}}))
		if ab != ba {
			t.Fatalf("diverged: s=%q a=%+v b=%+v: %q vs %q", s, a, b, ab, ba)
		}
	}
}

// Many edits from one stale base: every insert survives whole, and a base character
// disappears exactly when some edit deleted it.
func TestNoLostInsertsNoExtraDeletes(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	for i := 0; i < 20000; i++ {
		base := []rune("0123456789")[:r.Intn(11)]
		doc, log := string(base), []Edit(nil)
		deleted := map[rune]bool{}
		var inserted []string
		for j := 0; j < 6; j++ {
			op := randOp(r, len(base), fmt.Sprintf("<%c>", 'a'+j))
			if op.Insert != "" {
				inserted = append(inserted, op.Insert)
			}
			for _, c := range base[op.Pos : op.Pos+op.Delete] {
				deleted[c] = true
			}
			author := fmt.Sprint(r.Intn(3))
			ops := Rebase(op, author, log)
			doc, log = apply(t, doc, ops), append(log, Edit{author, ops})
		}
		for _, in := range inserted {
			if strings.Count(doc, in) != 1 {
				t.Fatalf("insert %q lost or duplicated in %q", in, doc)
			}
			doc = strings.Replace(doc, in, "", 1)
		}
		want := ""
		for _, c := range base {
			if !deleted[c] {
				want += string(c)
			}
		}
		if doc != want {
			t.Fatalf("base chars: got %q want %q (log %+v)", doc, want, log)
		}
	}
}

func TestValidate(t *testing.T) {
	for _, op := range []Op{{}, {Pos: -1, Insert: "x"}, {Pos: 4, Insert: "x"}, {Pos: 2, Delete: 2}, {Delete: 1, Insert: "x"}, {Delete: -1}, {Delete: 1 << 62, Pos: 1 << 62}} {
		if Validate(op, 3) == nil {
			t.Errorf("accepted %+v on length 3", op)
		}
	}
}
