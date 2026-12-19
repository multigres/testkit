// SPDX-License-Identifier: Apache-2.0

package modelcheck

import (
	"errors"
	"testing"
)

func TestMultipleRoots(t *testing.T) {
	rootA, rootB := vertex("a"), vertex("b")
	res := New(rootA, rootA, rootB).
		Actor(graph{name: "walk", moves: []graphMove{{"b", "go", "bad"}}}).
		Invariant("no bad", func(v vertex) error {
			if v == "bad" {
				return errors.New("bad state")
			}
			return nil
		}).Explore(Options{})
	if res.States != 3 || res.Truncated {
		t.Errorf("States=%d Truncated=%v, want 3 and false", res.States, res.Truncated)
	}
	if len(res.Violations) != 1 {
		t.Fatalf("violations = %+v, want one", res.Violations)
	}
	trace := res.Violations[0].Trace
	if len(trace) != 2 || trace[0].State != rootB || trace[1].State != "bad" {
		t.Errorf("trace = %+v, want b -> bad", trace)
	}

	limited := New(rootA, rootB).Explore(Options{MaxStates: 1})
	if limited.States != 1 || !limited.Truncated {
		t.Errorf("States=%d Truncated=%v, want 1 and true", limited.States, limited.Truncated)
	}
}

func TestMaxDepthBoundary(t *testing.T) {
	sys := New(vertex("0")).Actor(graph{name: "walk", moves: []graphMove{
		{"0", "go", "1"}, {"1", "go", "2"}, {"2", "go", "3"},
	}}).Invariant("never reaches 2", func(v vertex) error {
		if v == "2" {
			return errors.New("reached 2")
		}
		return nil
	})
	bounded := sys.Explore(Options{MaxDepth: 1})
	if bounded.States != 2 || !bounded.Truncated || len(bounded.Violations) != 0 {
		t.Errorf("bounded result = %+v, want 2 states, truncated, no violations", bounded)
	}
	unbounded := sys.Explore(Options{MaxDepth: 0})
	if unbounded.States != 4 || unbounded.Truncated || len(unbounded.Violations) != 1 {
		t.Errorf("unbounded result = %+v, want 4 states, complete, one violation", unbounded)
	}
}

func TestMaxStatesUnknownFutureAndCoverage(t *testing.T) {
	// stay follows refuse from root 0, so breaking out of the refusal
	// branch instead of skipping that one successor would drop stay's
	// coverage and fail below. return stays so the unknown marker on 0
	// still propagates back to 1.
	res := New(vertex("0")).Actor(graph{name: "walk", moves: []graphMove{
		{"0", "admit", "1"}, {"0", "refuse", "2"}, {"0", "stay", "0"}, {"1", "return", "0"},
	}}).Recoverable("unreachable", func(vertex) bool { return false }).
		Explore(Options{MaxStates: 2})
	if res.States != 2 || !res.Truncated {
		t.Errorf("States=%d Truncated=%v, want 2 and true", res.States, res.Truncated)
	}
	// 0 has a refused successor; 1 can return to 0, so neither is a known trap.
	if len(res.Violations) != 0 {
		t.Errorf("violations = %s, want none", formatAll(res.Violations))
	}
	for _, key := range []string{"walk/admit", "walk/refuse", "walk/stay", "walk/return"} {
		if res.Coverage[key] != 1 {
			t.Errorf("Coverage[%q] = %d, want 1", key, res.Coverage[key])
		}
	}
}
