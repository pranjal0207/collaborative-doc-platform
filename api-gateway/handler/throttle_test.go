package handler

import (
	"testing"
	"time"
)

func TestThrottle(t *testing.T) {
	th := &throttle{limit: 2}
	if !th.take("a") || !th.take("a") || th.take("a") {
		t.Fatal("want two attempts then a refusal")
	}
	if !th.take("b") {
		t.Fatal("another account was refused")
	}
	th.refund("a") // a right password costs nothing
	if !th.take("a") || th.take("a") {
		t.Fatal("refund should give back exactly one attempt")
	}
	th.window = time.Now().Add(-time.Minute)
	if !th.take("a") {
		t.Fatal("the next minute should start fresh")
	}
}
