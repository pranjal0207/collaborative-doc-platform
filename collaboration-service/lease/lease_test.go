package lease

import (
	"fmt"
	"os"
	"strconv"
	"testing"
)

// Replay one seed: LEASE_SEED=17 LEASE_FENCING=off go test -v -run Replay ./lease/
func TestReplay(t *testing.T) {
	v := os.Getenv("LEASE_SEED")
	if v == "" {
		t.Skip("set LEASE_SEED to replay one seed")
	}
	seed, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Print(Run(seed, os.Getenv("LEASE_FENCING") != "off").Trace)
}

func TestFencingOffFindsViolationAndIsDeterministic(t *testing.T) {
	seed := FirstViolation(10000, false)
	if seed == 0 {
		t.Fatal("no violating seed in 1..10000 with fencing off")
	}
	a, b := Run(seed, false), Run(seed, false)
	if a.Trace != b.Trace {
		t.Fatal("same seed produced different traces")
	}
	fmt.Printf("first failing seed with fencing off: %d\n%s", seed, a.Trace)
}

func TestFencingOnHoldsOver10000Seeds(t *testing.T) {
	for seed := int64(1); seed <= 10000; seed++ {
		if r := Run(seed, true); r.Violation != "" {
			t.Fatalf("seed %d: %s\n%s", seed, r.Violation, r.Trace)
		}
	}
}

// The result must not depend on the chosen parameters.
func TestSweep(t *testing.T) {
	const seeds = 2000
	configs, fewest, most := 0, seeds, 0
	for _, nodes := range []int{2, 3, 5} {
		for _, term := range []int{5, 10, 30} {
			for _, pauseIn := range []int{4, 12, 50} {
				for _, skew := range []int{0, term} {
					p := params{nodes: nodes, term: term, pauseIn: pauseIn, faultIn: 25, maxSkew: skew}
					broken := 0
					for seed := int64(1); seed <= seeds; seed++ {
						if r := run(seed, true, p); r.Violation != "" {
							t.Fatalf("%+v seed %d: %s\n%s", p, seed, r.Violation, r.Trace)
						}
						if run(seed, false, p).Violation != "" {
							broken++
						}
					}
					if broken == 0 {
						t.Errorf("%+v never violates without fencing, so it tests nothing", p)
					}
					configs, fewest, most = configs+1, min(fewest, broken), max(most, broken)
				}
			}
		}
	}
	t.Logf("%d configurations x %d seeds: none violate with fencing; without it %d..%d seeds per configuration do", configs, seeds, fewest, most)
}
