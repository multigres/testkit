// SPDX-License-Identifier: Apache-2.0

package modelcheck

import (
	"errors"
	"iter"
	"reflect"
	"testing"
)

func TestAcyclic(t *testing.T) {
	tests := []struct {
		name   string
		moves  []graphMove
		actors []string
		cycle  bool
		trace  []vertex
		start  int
	}{
		{name: "dag", moves: []graphMove{{"a", "go", "b"}, {"a", "go", "c"}, {"b", "go", "c"}}},
		{
			name:  "self",
			moves: []graphMove{{"a", "go", "a"}},
			cycle: true,
			trace: []vertex{"a", "a"},
		},
		{
			name:  "two behind prefix",
			moves: []graphMove{{"a", "go", "b"}, {"b", "go", "c"}, {"c", "go", "b"}},
			cycle: true,
			trace: []vertex{"a", "b", "c", "b"},
			start: 1,
		},
		{
			name: "multiple",
			moves: []graphMove{
				{"a", "go", "b"},
				{"b", "go", "c"},
				{"c", "go", "d"},
				{"d", "go", "b"},
			},
			cycle: true,
			trace: []vertex{"a", "b", "c", "d", "b"},
			start: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var previous Result[vertex]
			for _, workers := range []int{1, 4} {
				res := New(
					vertex("a"),
				).Actor(graph{"g", tt.moves}).
					Acyclic("cycle").
					Explore(Options{Workers: workers})
				if workers == 4 && !reflect.DeepEqual(previous, res) {
					t.Fatalf("worker results differ: %#v %#v", previous, res)
				}
				previous = res
				v, ok := res.Violation("cycle")
				if ok != tt.cycle {
					t.Fatalf("violation = %v", ok)
				}
				if !ok {
					continue
				}
				var got []vertex
				for _, step := range v.Trace {
					got = append(got, step.State)
				}
				if v.Kind != "acyclic" || v.CycleStart != tt.start ||
					!reflect.DeepEqual(got, tt.trace) {
					t.Fatalf("violation: %#v", v)
				}
			}
		})
	}
}

func TestAcyclicDisconnected(t *testing.T) {
	tests := []struct {
		name     string
		sys      *System[vertex]
		property string
		start    int
		trace    []Step[vertex]
	}{
		{
			name: "later initial root",
			sys: New(vertex("a"), vertex("b")).
				Actor(graph{"g", []graphMove{{"b", "go", "b"}}}).Acyclic("cycle"),
			property: "cycle",
			trace:    []Step[vertex]{{State: "b"}, {Actor: "g", Move: "go b", State: "b"}},
		},
		{
			name: "excluded bridge",
			sys: New(vertex("a")).
				Actor(graph{"bridge", []graphMove{{"a", "go", "b"}}}).
				Actor(graph{"work", []graphMove{{"b", "go", "c"}, {"c", "go", "b"}}}).
				Acyclic("work acyclic", "work"),
			property: "work acyclic",
			start:    1,
			trace: []Step[vertex]{
				{State: "a"},
				{Actor: "bridge", Move: "go b", State: "b"},
				{Actor: "work", Move: "go c", State: "c"},
				{Actor: "work", Move: "go b", State: "b"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, workers := range []int{1, 4} {
				v, ok := tt.sys.Explore(Options{Workers: workers}).Violation(tt.property)
				if !ok || v.Kind != "acyclic" || v.CycleStart != tt.start ||
					!reflect.DeepEqual(v.Trace, tt.trace) {
					t.Fatalf("workers %d: violation = %#v, found = %v", workers, v, ok)
				}
			}
		})
	}
}

type sameNameCycleActor struct{}

func (sameNameCycleActor) Name() string { return "g" }

func (sameNameCycleActor) Moves(s vertex) iter.Seq2[string, vertex] {
	return func(yield func(string, vertex) bool) {
		if s == "a" && yield("step", "b") {
			yield("step", "a")
		}
	}
}

func TestAcyclicSameNameMoveOrdinal(t *testing.T) {
	want := []Step[vertex]{{State: "a"}, {Actor: "g", Move: "step", State: "a"}}
	for _, workers := range []int{1, 4} {
		v, ok := New(vertex("a")).Actor(sameNameCycleActor{}).Acyclic("cycle").
			Explore(Options{Workers: workers}).Violation("cycle")
		if !ok || v.Kind != "acyclic" || v.CycleStart != 0 || !reflect.DeepEqual(v.Trace, want) {
			t.Fatalf("workers %d: violation = %#v, found = %v", workers, v, ok)
		}
	}
}

func TestAcyclicFilteredAndTruncated(t *testing.T) {
	sys := New(
		vertex("a"),
	).Actor(graph{"forward", []graphMove{{"a", "go", "b"}, {"b", "go", "b"}, {"b", "go", "c"}}}).
		Actor(graph{"back", []graphMove{{"b", "go", "a"}}}).
		Acyclic("forward", "forward").
		Acyclic("back", "back").
		Acyclic("both")
	res := sys.Explore(Options{MaxStates: 2, Workers: 1})
	if !res.Truncated {
		t.Fatal("expected truncation")
	}
	if _, ok := res.Violation("forward"); !ok {
		t.Fatal("missed self loop")
	}
	if _, ok := res.Violation("back"); ok {
		t.Fatal("back actor alone has no cycle")
	}
	if _, ok := res.Violation("both"); !ok {
		t.Fatal("missed cycle")
	}
}

func TestAcyclicUnknownActor(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("expected panic")
		}
	}()
	New(vertex("a")).Acyclic("cycle", "missing").Explore(Options{})
}

func TestAcyclicFormat(t *testing.T) {
	v := New(vertex("a")).Actor(graph{"g", []graphMove{{"a", "go", "b"}, {"b", "go", "b"}}}).Acyclic("loop").Explore(Options{}).Violations[0]
	want := "acyclic loop: cycle\n  0. initial\n     + a\n  1. g: go b\n     cycle starts here\n     - a\n     + b\n  2. g: go b\n     loops to cycle start\n"
	if got := FormatViolation(v); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestReachable(t *testing.T) {
	for _, workers := range []int{1, 4} {
		sys := New(
			counter{},
		).Actor(adder{"add", 1, 3}).
			Reachable("yes", func(c counter) bool { return c.n == 2 }).
			Reachable("no", func(c counter) bool { return c.n == 4 })
		res := sys.Explore(Options{Workers: workers})
		if _, ok := res.Violation("yes"); ok {
			t.Fatal("reachable goal failed")
		}
		v, ok := res.Violation("no")
		if !ok || v.Kind != "reachable" || len(v.Trace) != 0 ||
			FormatViolation(v) != "reachable no: no reachable state satisfies goal\n" {
			t.Fatalf("%#v", v)
		}
		if _, ok := sys.Explore(Options{Workers: workers, MaxDepth: 1}).Violation("no"); ok {
			t.Fatal("truncated goal reported")
		}
	}
}

func TestStopping(t *testing.T) {
	for _, opts := range []Options{{StopOnViolation: true}, {StopOnProperty: "bad"}, {StopOnProperty: "goal"}} {
		sys := New(counter{}).Actor(adder{"add", 1, 10}).Invariant("bad", func(c counter) error {
			if c.n == 2 {
				return errors.New("bad")
			}
			return nil
		}).Reachable("goal", func(c counter) bool { return c.n == 2 }).Reachable("absent", func(c counter) bool { return c.n == 99 }).Recoverable("recover", func(c counter) bool { return c.n == 99 })
		opts.Workers = 1
		one := sys.Explore(opts)
		opts.Workers = 4
		four := sys.Explore(opts)
		if !reflect.DeepEqual(one, four) || !one.Truncated || one.States != 3 {
			t.Fatalf("results: %#v %#v", one, four)
		}
		if _, ok := one.Violation("absent"); ok {
			t.Fatal("false unreachable")
		}
		if _, ok := one.Violation("recover"); ok {
			t.Fatal("false trap")
		}
	}
}

// The stopping chunk has already been merged: its edges must remain usable,
// while the rest of the frontier has an unknown future.
func TestStoppingMidLevelFrontier(t *testing.T) {
	sys := New(vertex("a")).
		Actor(graph{"walk", []graphMove{
			{"a", "go", "b"}, {"a", "go", "c"}, {"b", "go", "b"},
		}}).
		Actor(graph{"trigger", []graphMove{{"b", "go", "goal"}}}).
		Reachable("hit", func(v vertex) bool { return v == "goal" }).
		Recoverable("never", func(vertex) bool { return false }).
		Recoverable("walk trap", func(vertex) bool { return false }, "walk").
		Acyclic("no cycle")

	var previous Result[vertex]
	for _, workers := range []int{1, 4} {
		res := sys.Explore(Options{Workers: workers, StopOnProperty: "hit"})
		if workers == 4 && !reflect.DeepEqual(previous, res) {
			t.Fatalf("worker results differ: %#v %#v", previous, res)
		}
		previous = res
		wantWitness := []Step[vertex]{
			{State: "a"},
			{Actor: "walk", Move: "go b", State: "b"},
			{Actor: "trigger", Move: "go goal", State: "goal"},
		}
		witness, ok := res.Witness("hit")
		if !res.Truncated || res.States != 4 || res.Edges != 4 || !ok ||
			!reflect.DeepEqual(witness, wantWitness) {
			t.Fatalf("workers %d: result %#v, witness %#v", workers, res, witness)
		}
		if v, ok := res.Violation("never"); ok {
			t.Fatalf("unknown frontier reported as trap: %#v", v)
		}
		// Ignoring the trigger edge isolates b from the unknown frontier, so
		// its known self-loop is a trap even though c is still unexplored.
		trap, ok := res.Violation("walk trap")
		if !ok || trap.Kind != "recoverable" || len(trap.Trace) != 2 || trap.Trace[1].State != "b" {
			t.Fatalf("workers %d: expected trap at b: %#v", workers, trap)
		}
		cycle, ok := res.Violation("no cycle")
		wantCycle := []Step[vertex]{
			{State: "a"},
			{Actor: "walk", Move: "go b", State: "b"},
			{Actor: "walk", Move: "go b", State: "b"},
		}
		if !ok || cycle.Kind != "acyclic" || cycle.CycleStart != 1 ||
			!reflect.DeepEqual(cycle.Trace, wantCycle) {
			t.Fatalf("workers %d: expected self-loop at b: %#v", workers, cycle)
		}
	}
}

func TestAcyclicExcludedActor(t *testing.T) {
	sys := New(
		vertex("a"),
	).Actor(graph{"forward", []graphMove{{"a", "go", "b"}}}).
		Actor(graph{"back", []graphMove{{"b", "go", "a"}}}).
		Acyclic("forward", "forward").
		Acyclic("both")
	result := sys.Explore(Options{})
	if _, ok := result.Violation("forward"); ok {
		t.Fatal("cycle needs excluded actor")
	}
	if _, ok := result.Violation("both"); !ok {
		t.Fatal("missed cycle using both actors")
	}
}

func TestStoppingInitialWitness(t *testing.T) {
	result := New(
		counter{},
	).Actor(adder{"add", 1, 3}).
		Reachable("goal", func(c counter) bool { return c.n == 0 }).
		Reachable("absent", func(c counter) bool { return c.n == 99 }).
		Explore(Options{StopOnProperty: "goal"})
	if !result.Truncated || result.States != 1 || result.Edges != 0 {
		t.Fatalf("%#v", result)
	}
	if _, ok := result.Violation("absent"); ok {
		t.Fatal("false unreachable")
	}
}

func TestReachableWitness(t *testing.T) {
	sys := New(
		counter{},
	).Actor(adder{"add", 1, 10}).
		Reachable("goal", func(c counter) bool { return c.n == 2 })
	want := []Step[counter]{
		{State: counter{0}},
		{Actor: "add", Move: "add 1", State: counter{1}},
		{Actor: "add", Move: "add 1", State: counter{2}},
	}
	for _, workers := range []int{1, 4} {
		found := sys.Explore(Options{Workers: workers, StopOnProperty: "goal", MaxStates: 10})
		trace, ok := found.Witness("goal")
		if !found.Truncated || !ok || !reflect.DeepEqual(trace, want) {
			t.Fatalf("workers %d: found = %#v, trace = %#v", workers, found, trace)
		}
		if _, ok := found.Violation("goal"); ok {
			t.Fatal("witness reported as violation")
		}
		missed := sys.Explore(Options{Workers: workers, StopOnProperty: "goal", MaxStates: 2})
		if !missed.Truncated {
			t.Fatalf("workers %d: expected truncated result", workers)
		}
		if _, ok := missed.Witness("goal"); ok {
			t.Fatal("unexpected witness")
		}
		if _, ok := missed.Violation("goal"); ok {
			t.Fatal("false unreachable violation")
		}
	}
}

func TestDuplicatePropertyNames(t *testing.T) {
	registrations := []struct {
		name string
		add  func(*System[counter])
	}{
		{
			"invariant",
			func(sys *System[counter]) { sys.Invariant("p", func(counter) error { return nil }) },
		},
		{
			"recoverable",
			func(sys *System[counter]) { sys.Recoverable("p", func(counter) bool { return true }) },
		},
		{
			"reachable",
			func(sys *System[counter]) { sys.Reachable("p", func(counter) bool { return true }) },
		},
		{"acyclic", func(sys *System[counter]) { sys.Acyclic("p") }},
	}
	for _, first := range registrations {
		for _, second := range registrations {
			t.Run(first.name+"/"+second.name, func(t *testing.T) {
				sys := New(counter{})
				first.add(sys)
				defer func() {
					if got := recover(); got != `modelcheck: duplicate property "p"` {
						t.Errorf("panic = %v, want duplicate property p", got)
					}
				}()
				second.add(sys)
			})
		}
	}
}

func TestDuplicateReachableWitness(t *testing.T) {
	sys := New(counter{}).Actor(adder{"add", 1, 3}).
		Reachable("goal", func(c counter) bool { return c.n == 1 })
	defer func() {
		if got := recover(); got != `modelcheck: duplicate property "goal"` {
			t.Errorf("panic = %v, want duplicate property goal", got)
		}
	}()
	// A second goal at depth three must not overwrite the depth-one witness.
	sys.Reachable("goal", func(c counter) bool { return c.n == 3 })
}

func TestReachableInitialWitness(t *testing.T) {
	res := New(vertex("start")).
		Reachable("at start", func(v vertex) bool { return v == "start" }).
		Explore(Options{})
	trace, ok := res.Witness("at start")
	if !ok || len(trace) != 1 || trace[0].State != "start" {
		t.Fatalf("initial witness: ok = %v, trace = %#v", ok, trace)
	}
}

func TestReachableBatchedWitnesses(t *testing.T) {
	sys := New(vertex("root")).Actor(graph{"g", []graphMove{
		{"root", "go", "a"},
		{"root", "go", "b"},
		{"root", "go", "c"},
		{"b", "go", "d"},
	}}).
		Reachable("non-first", func(v vertex) bool { return v == "b" }).
		Reachable("earliest", func(v vertex) bool { return v == "b" || v == "c" || v == "d" })
	want := []Step[vertex]{{State: "root"}, {Actor: "g", Move: "go b", State: "b"}}
	for _, workers := range []int{1, 4} {
		res := sys.Explore(Options{Workers: workers})
		for _, name := range []string{"non-first", "earliest"} {
			trace, ok := res.Witness(name)
			if !ok || !reflect.DeepEqual(trace, want) {
				t.Errorf(
					"workers %d, %s: ok = %v, trace = %#v, want %#v",
					workers, name, ok, trace, want,
				)
			}
		}
	}
}
