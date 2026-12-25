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
