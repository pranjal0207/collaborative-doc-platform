package ordering

import (
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
)

// oldDoc models the previous SyncChanges: doc.Content = req.Changes, no version check.
type oldDoc struct {
	mu      sync.Mutex
	content string
}

func (d *oldDoc) set(c string) { d.mu.Lock(); d.content = c; d.mu.Unlock() }

func TestOldBehaviourLosesFirstEdit(t *testing.T) {
	d := &oldDoc{content: "base"}
	d.set("alice edit") // both started from the same base
	d.set("bob edit")
	if d.content != "bob edit" {
		t.Fatalf("expected last write wins, got %q", d.content)
	}
	// alice's edit is gone and nobody was told: that is the bug.
}

func TestStaleWriterGetsConflictAndFirstEditSurvives(t *testing.T) {
	var d Doc
	if _, err := d.Apply(0, "alice edit"); err != nil {
		t.Fatal(err)
	}
	_, err := d.Apply(0, "bob edit") // bob also started from version 0
	var c *ConflictError
	if !errors.As(err, &c) || c.Current != 1 || c.Base != 0 {
		t.Fatalf("want conflict at current=1, got %v", err)
	}
	if v, content := d.Snapshot(); v != 1 || content != "alice edit" {
		t.Fatalf("got v=%d %q", v, content)
	}
	if v, err := d.Apply(c.Current, "bob rebased"); err != nil || v != 2 { // retry from the current version
		t.Fatalf("retry failed: v=%d err=%v", v, err)
	}
}

func TestConcurrentWritersOneWinnerPerVersion(t *testing.T) {
	const writers, rounds = 64, 50
	var d Doc
	var wins, conflicts atomic.Int64
	var mu sync.Mutex
	seen := map[uint64]int{}
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := 0; r < rounds; r++ {
				base, _ := d.Snapshot()
				v, err := d.Apply(base, "x")
				if err == nil {
					wins.Add(1)
					mu.Lock()
					seen[v]++
					mu.Unlock()
				} else {
					conflicts.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	n := wins.Load()
	if n == 0 || wins.Load()+conflicts.Load() != writers*rounds {
		t.Fatalf("wins=%d conflicts=%d", n, conflicts.Load())
	}
	for v := uint64(1); v <= uint64(n); v++ { // gap-free 1..n, each exactly once
		if seen[v] != 1 {
			t.Fatalf("version %d won %d times", v, seen[v])
		}
	}
	if len(seen) != int(n) {
		t.Fatalf("unexpected versions: %d distinct for %d wins", len(seen), n)
	}
	if v, _ := d.Snapshot(); v != uint64(n) {
		t.Fatalf("final version %d != wins %d", v, n)
	}
}

// Documents bug 2: JoinDocument used to call http.HandleFunc("/ws") on every join.
func TestServeMuxPanicsOnDuplicatePattern(t *testing.T) {
	mux := http.NewServeMux()
	h := func(http.ResponseWriter, *http.Request) {}
	mux.HandleFunc("/ws", h)
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic on second registration")
		}
	}()
	mux.HandleFunc("/ws", h)
}
