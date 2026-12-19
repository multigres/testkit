// SPDX-License-Identifier: Apache-2.0

package modelcheck

import (
	"fmt"
	"iter"
	"reflect"
	"runtime"
	"testing"
)

type busyFanout struct{}

func (busyFanout) Name() string { return "busy" }
func (busyFanout) Moves(c counter) iter.Seq2[string, counter] {
	return func(yield func(string, counter) bool) {
		x := uint64(c.n + 1) // #nosec G115 -- the fixture only generates nonnegative values.
		for range 3000 {
			x ^= x << 13
			x ^= x >> 7
			x ^= x << 17
		}
		if x == 0 {
			panic("impossible")
		}
		for i := 1; i <= 8 && c.n*8+i < 8192; i++ {
			if !yield(fmt.Sprint(i), counter{n: c.n*8 + i}) {
				return
			}
		}
	}
}

func BenchmarkStopParallel(b *testing.B) {
	for _, workers := range []int{1, 4, runtime.GOMAXPROCS(0)} {
		b.Run(fmt.Sprintf("workers=%d", workers), func(b *testing.B) {
			sys := New(
				counter{},
			).Actor(busyFanout{}).
				Invariant("valid", func(counter) error { return nil })
			for range b.N {
				sys.Explore(Options{Workers: workers, StopOnViolation: true})
			}
		})
	}
}

type stopFanout struct{ panicAt int }

func (stopFanout) Name() string { return "tree" }
func (f stopFanout) Moves(c counter) iter.Seq2[string, counter] {
	return func(yield func(string, counter) bool) {
		if f.panicAt > 0 && c.n == f.panicAt {
			panic("tree panic")
		}
		for i := 1; i <= 8 && c.n*8+i < 300; i++ {
			if !yield(fmt.Sprint(i), counter{n: c.n*8 + i}) {
				return
			}
		}
	}
}

func stopSystem(panicAt int) *System[counter] {
	return New(counter{}).Actor(stopFanout{panicAt}).
		Invariant("twenty", func(c counter) error {
			if c.n == 20 {
				return fmt.Errorf("twenty")
			}
			return nil
		}).
		Reachable("goal", func(c counter) bool { return c.n == 20 }).
		Reachable("later", func(c counter) bool { return c.n == 200 }).
		Recoverable("recover", func(c counter) bool { return c.n == 299 }).Acyclic("acyclic")
}

func TestStopParallelEquivalence(t *testing.T) {
	old := chunkNodesPerWorker
	t.Cleanup(func() { chunkNodesPerWorker = old })
	for _, opts := range []Options{{StopOnViolation: true}, {StopOnProperty: "twenty"}, {StopOnProperty: "goal"}} {
		chunkNodesPerWorker = 1
		opts.Workers = 1
		want := stopSystem(0).Explore(opts)
		if !want.Truncated || want.States >= 300 {
			t.Fatalf("fixture did not stop: %+v", want)
		}
		for _, size := range []int{1, 2, 9, 64} {
			for _, workers := range []int{1, 2, 4, 8} {
				chunkNodesPerWorker = size
				opts.Workers = workers
				got := stopSystem(0).Explore(opts)
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("size=%d options=%+v: got %+v want %+v", size, opts, got, want)
				}
			}
		}
	}
}

func TestStopParallelPanic(t *testing.T) {
	opts := Options{Workers: 4, StopOnViolation: true}
	stopSystem(3).Explore(opts)
	func() {
		defer func() {
			p, ok := recover().(*workerPanic)
			if !ok || p.item != 0 || p.value != "tree panic" || p.stack == "" {
				t.Fatalf("panic = %#v, want worker panic at item 0 with tree panic and stack", p)
			}
		}()
		stopSystem(1).Explore(opts)
		t.Fatal("expected panic")
	}()
	expectPanic(t, "tree panic", func() { stopSystem(3).Explore(Options{Workers: 4}) })
}

func TestStopParallelNeverStops(t *testing.T) {
	sys := New(counter{}).Actor(stopFanout{}).Invariant("valid", func(counter) error { return nil })
	want := sys.Explore(Options{Workers: 1})
	for _, workers := range []int{1, 2, 4, 8} {
		got := sys.Explore(Options{Workers: workers, StopOnViolation: true})
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("workers=%d got %+v want %+v", workers, got, want)
		}
	}
}

// nestingTree runs a parallel Explore that panics inside its own Moves, so
// the outer run sees a *workerPanic that belongs to the inner run.
type nestingTree struct{}

func (nestingTree) Name() string { return "nest" }
func (nestingTree) Moves(c counter) iter.Seq2[string, counter] {
	if c.n == 0 {
		stopSystem(3).Explore(Options{Workers: 4})
	}
	return stopFanout{}.Moves(c)
}

func TestStopParallelNestedPanic(t *testing.T) {
	for _, workers := range []int{1, 4} {
		expectPanic(t, "tree panic", func() {
			New(counter{}).Actor(nestingTree{}).
				Invariant("valid", func(counter) error { return nil }).
				Explore(Options{Workers: workers, StopOnViolation: true})
		})
	}
}

type exitingTree struct{ at int }

func (exitingTree) Name() string { return "exit" }
func (f exitingTree) Moves(c counter) iter.Seq2[string, counter] {
	if c.n == f.at {
		runtime.Goexit()
	}
	return stopFanout{}.Moves(c)
}

func TestStopParallelGoexit(t *testing.T) {
	sys := func(at int) *System[counter] {
		return New(counter{}).Actor(exitingTree{at}).
			Invariant("twenty", func(c counter) error {
				if c.n == 20 {
					return fmt.Errorf("twenty")
				}
				return nil
			})
	}
	sys(3).Explore(Options{Workers: 4, StopOnViolation: true})
	expectPanic(
		t,
		"runtime.Goexit",
		func() { sys(1).Explore(Options{Workers: 4, StopOnViolation: true}) },
	)
}

// countingTree tracks expansions, including any trace replay after exploration.
type countingTree struct{ calls *[]int }

func (countingTree) Name() string { return "tree" }
func (f countingTree) Moves(c counter) iter.Seq2[string, counter] {
	*f.calls = append(*f.calls, c.n)
	return stopFanout{}.Moves(c)
}

func TestStopParallelOneWorkerNoSpeculation(t *testing.T) {
	var calls []int
	New(counter{}).Actor(countingTree{&calls}).
		Invariant("twenty", func(c counter) error {
			if c.n == 20 {
				return fmt.Errorf("twenty")
			}
			return nil
		}).Explore(Options{Workers: 1, StopOnViolation: true})
	seen := map[int]bool{}
	for _, n := range calls {
		if n > 2 {
			t.Fatalf("expanded state %d after stop; calls: %v", n, calls)
		}
		seen[n] = true
	}
	if !seen[0] || !seen[1] || !seen[2] {
		t.Fatalf("missing expected expansions: %v", calls)
	}
}
