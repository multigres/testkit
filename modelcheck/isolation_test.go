// SPDX-License-Identifier: Apache-2.0

package modelcheck

import (
	"errors"
	"fmt"
	"iter"
	"reflect"
	"strings"
	"testing"
)

type mutableState struct{ values []int }

func (s mutableState) Clone() mutableState {
	return mutableState{values: append([]int(nil), s.values...)}
}

func (s mutableState) Key() string { return fmt.Sprint(s.values) }

type mutableActor struct {
	name  string
	moves func(mutableState) iter.Seq2[string, mutableState]
}

func (a mutableActor) Name() string                                         { return a.name }
func (a mutableActor) Moves(s mutableState) iter.Seq2[string, mutableState] { return a.moves(s) }

func TestActorsReceiveIsolatedParentStates(t *testing.T) {
	first := mutableActor{"first", func(s mutableState) iter.Seq2[string, mutableState] {
		return func(yield func(string, mutableState) bool) {
			if s.values[0] == 0 {
				s.values[0] = 1
				yield("first", s)
			}
		}
	}}
	last := mutableActor{"last", func(s mutableState) iter.Seq2[string, mutableState] {
		return func(yield func(string, mutableState) bool) {
			if s.values[0] == 0 {
				s.values[0] = 2
				yield("last", s)
			}
		}
	}}
	res := New(mutableState{[]int{0}}).Actor(first).Actor(last).Explore(Options{Workers: 1})
	if res.States != 3 || res.Coverage["last/last"] != 1 {
		t.Errorf("states=%d coverage=%v, want 3 states and last move", res.States, res.Coverage)
	}
}

func TestAttachRegistersActorName(t *testing.T) {
	sys := New(mutableState{[]int{0}}).Attach(
		func(s mutableState) counter { return counter{n: s.values[0]} },
		func(s mutableState, c counter) mutableState { s.values[0] = c.n; return s },
		adder{name: "same"},
	)
	defer func() {
		if got := fmt.Sprint(recover()); !strings.Contains(got, "duplicate actor") {
			t.Errorf("panic = %q, want duplicate actor", got)
		}
	}()
	sys.Actor(mutableActor{name: "same"})
}

func TestAttachSetterReceivesFreshCloneForEachSuccessor(t *testing.T) {
	initial := mutableState{[]int{0}}
	res := New(initial).Attach(
		func(s mutableState) counter { return counter{n: s.values[0]} },
		func(s mutableState, c counter) mutableState { s.values[0] = c.n; return s },
		duplicateNames{},
	).Invariant("not one", func(s mutableState) error {
		if s.values[0] == 1 {
			return errors.New("one")
		}
		return nil
	}).Invariant("not two", func(s mutableState) error {
		if s.values[0] == 2 {
			return errors.New("two")
		}
		return nil
	}).Explore(Options{Workers: 1, MaxDepth: 1})
	if len(res.Violations) != 2 {
		t.Fatalf("violations = %d, want 2", len(res.Violations))
	}
	for i, v := range res.Violations {
		if len(v.Trace) != 2 {
			t.Fatalf("trace %d has %d steps, want 2", i, len(v.Trace))
		}
		got := []int{v.Trace[0].State.values[0], v.Trace[1].State.values[0]}
		if want := []int{0, i + 1}; !reflect.DeepEqual(got, want) {
			t.Errorf("trace %d = %v, want %v", i, got, want)
		}
	}
	if initial.values[0] != 0 {
		t.Errorf("initial state = %v after exploration, want [0]", initial.values)
	}
}

func TestReplayClonesMutableParentsAndInitialState(t *testing.T) {
	initial := mutableState{[]int{0}}
	actor := mutableActor{"branch", func(s mutableState) iter.Seq2[string, mutableState] {
		return func(yield func(string, mutableState) bool) {
			if s.values[0] != 0 {
				return
			}
			s.values[0]++
			one := s.Clone()
			if !yield("one", one) {
				return
			}
			two := s.Clone()
			two.values[0]++
			yield("two", two)
		}
	}}
	res := New(initial).Actor(actor).
		Invariant("not one", func(s mutableState) error {
			if s.values[0] == 1 {
				return errors.New("one")
			}
			return nil
		}).Invariant("not two", func(s mutableState) error {
		if s.values[0] == 2 {
			return errors.New("two")
		}
		return nil
	}).Explore(Options{Workers: 1})
	if len(res.Violations) != 2 {
		t.Fatalf("violations = %d, want 2", len(res.Violations))
	}
	for i, v := range res.Violations {
		if len(v.Trace) != 2 {
			t.Fatalf("trace %d has %d steps, want 2", i, len(v.Trace))
		}
		got := []int{v.Trace[0].State.values[0], v.Trace[1].State.values[0]}
		if want := []int{0, i + 1}; !reflect.DeepEqual(got, want) {
			t.Errorf("trace %d = %v, want %v", i, got, want)
		}
	}
	res.Violations[0].Trace[0].State.values[0] = 99
	if initial.values[0] != 0 {
		t.Errorf("initial state = %v after changing trace, want [0]", initial.values)
	}
}
