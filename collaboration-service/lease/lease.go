// Package lease is a seeded, deterministic SIMULATION of the proposed design "document ownership as a
// lease with a fencing token". It is a MODEL: the store is in memory (the proposal would use DynamoDB
// conditional writes), time is virtual, and nothing here is wired into the collaboration service.
package lease

import (
	"fmt"
	"math/rand"
	"strings"
)

const (
	leaseTerm = 10 // virtual ticks a lease lasts
	numNodes  = 3
	maxSteps  = 80
)

type entry struct {
	Seq, Token uint64
	Node       int
}

// store models the document log plus lease row. Append is the single conditional write.
type store struct {
	floor, nextToken uint64
	holder           int
	expiry           int
	head             uint64
	log              []entry
}

// acquire hands out the lease only when the old one has expired (or renews it for the latest holder); each grant gets a strictly higher token
// and raises the floor, which is what later fences off the previous owner.
func (s *store) acquire(node, now int) (uint64, bool) {
	if s.nextToken > 0 && s.holder == node { // renewal by the latest holder keeps its token
		s.expiry = now + leaseTerm
		return s.nextToken, true
	}
	if s.nextToken > 0 && now < s.expiry {
		return 0, false
	}
	s.nextToken++
	s.floor = s.nextToken
	s.holder, s.expiry = node, now+leaseTerm
	return s.nextToken, true
}

// append is accepted only if seq == head+1, and (when fencing is on) token >= floor.
func (s *store) append(e entry, fencing bool) string {
	if fencing && e.Token < s.floor {
		return "rejected: token below floor"
	}
	if e.Seq != s.head+1 {
		return "rejected: seq not head+1"
	}
	s.head++
	s.log = append(s.log, e)
	return ""
}

type node struct {
	token      uint64
	believeEnd int // when this node thinks its lease ends
	pausedTill int
	justWoke   bool // first step after a pause trusts the stale belief: it cannot know time passed
}

type msg struct {
	deliverAt int
	e         entry
}

// Result is one run: the readable trace and the first invariant violation ("" if none).
type Result struct {
	Trace     string
	Violation string
}

// Run simulates one seed. The same (seed, fencing) always yields a byte-identical Result.
func Run(seed int64, fencing bool) Result {
	rng := rand.New(rand.NewSource(seed))
	var b strings.Builder
	s := &store{}
	nodes := make([]node, numNodes)
	var inflight []msg
	now := 0
	logf := func(f string, a ...any) { fmt.Fprintf(&b, "t=%03d "+f+"\n", append([]any{now}, a...)...) }
	fail := func(v string) Result { logf("VIOLATION %s", v); return Result{b.String(), v} }
	fmt.Fprintf(&b, "seed=%d fencing=%v\n", seed, fencing)

	for step := 0; step < maxSteps; step++ {
		now += 1 + rng.Intn(3)
		// deliver due messages in send order (slice order is deterministic)
		rest := inflight[:0]
		for _, m := range inflight {
			if m.deliverAt > now {
				rest = append(rest, m)
				continue
			}
			floorAtApply := s.floor
			if why := s.append(m.e, fencing); why != "" {
				logf("store: append(seq=%d tok=%d) from n%d %s (floor=%d head=%d)", m.e.Seq, m.e.Token, m.e.Node, why, s.floor, s.head)
				continue
			}
			logf("store: append(seq=%d tok=%d) from n%d ACCEPTED (floor=%d)", m.e.Seq, m.e.Token, m.e.Node, floorAtApply)
			if m.e.Token < floorAtApply {
				return fail(fmt.Sprintf("inv1: accepted token %d below floor %d", m.e.Token, floorAtApply))
			}
		}
		inflight = rest
		if v := checkLog(s); v != "" {
			return fail(v)
		}

		i := rng.Intn(numNodes)
		n := &nodes[i]
		if now < n.pausedTill {
			continue
		}
		if rng.Intn(12) == 0 { // inject a pause: stall past the lease, then wake with a stale belief
			n.pausedTill = now + leaseTerm + 1 + rng.Intn(2*leaseTerm)
			n.justWoke = true
			logf("n%d pauses until t=%d (believes lease ends t=%d)", i, n.pausedTill, n.believeEnd)
			continue
		}
		valid := n.token != 0 && (n.justWoke || now < n.believeEnd)
		if n.justWoke && n.token != 0 {
			logf("n%d wakes still believing it owns the doc (token %d)", i, n.token)
		}
		n.justWoke = false
		if !valid {
			if tok, ok := s.acquire(i, now); ok {
				n.token, n.believeEnd = tok, now+leaseTerm
				logf("n%d acquires lease token=%d until t=%d, floor=%d", i, tok, n.believeEnd, s.floor)
			}
			continue
		}
		e := entry{Seq: s.head + 1, Token: n.token, Node: i}
		d := rng.Intn(5) // message delay
		inflight = append(inflight, msg{now + d, e})
		logf("n%d sends append(seq=%d tok=%d) delay=%d", i, e.Seq, e.Token, d)
	}
	return Result{Trace: b.String()}
}

// checkLog tests inv2 (gapless, monotonic seq) and inv3 (writers never interleave: tokens in the log
// never decrease, i.e. no old owner is accepted after a newer one).
func checkLog(s *store) string {
	for i, e := range s.log {
		if e.Seq != uint64(i+1) {
			return fmt.Sprintf("inv2: log[%d] has seq %d", i, e.Seq)
		}
		if i > 0 && e.Token < s.log[i-1].Token {
			return fmt.Sprintf("inv3: n%d accepted with token %d after n%d with token %d (overlapping owners)", e.Node, e.Token, s.log[i-1].Node, s.log[i-1].Token)
		}
	}
	return ""
}

// FirstViolation searches seeds 1..max and returns the first failing seed, or 0.
func FirstViolation(max int64, fencing bool) int64 {
	for seed := int64(1); seed <= max; seed++ {
		if Run(seed, fencing).Violation != "" {
			return seed
		}
	}
	return 0
}
