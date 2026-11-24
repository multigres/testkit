// SPDX-License-Identifier: Apache-2.0

package ctrltest

import (
	"context"
	"fmt"
	"strconv"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
)

// WatchOverPasses watches the one object at key, of list's kind, until at
// least passes more reconciles of key by controller have completed, calls
// check on every stored write to it, and returns the writes and the passes
// that completed.
//
// It is the measurement RequireQuiescent cannot make for a controller that
// is meant to keep requeueing, such as one waiting on state outside the
// cluster: under requeue compression that controller is never quiet, so the
// useful question is how often it writes per pass and what each write
// contains, not whether it stops.
//
// The window opens with the object read and the watch started from that
// read's resourceVersion; only then is the time taken from which passes count,
// and a pass counts only if it started after that time, so no counted pass can
// have written before the watch. Passes are counted when they complete, and
// the count says nothing about writes still in flight, so the window closes
// with a fence rather than a wait: once the passes have completed the object
// is read again, and the watch is drained through that resourceVersion. A
// write any counted pass made is at or below it. This relies on
// resourceVersion being one increasing counter, which holds for the envtest
// API server the suite runs (see events.go). An object deleted during the
// window fails the closing read.
//
// controller must reconcile key itself, so its passes run without a trigger;
// a pass that is gated is not counted. A watch that closes or reports an
// error fails the test, since a write could have been missed.
func (s *Suite) WatchOverPasses(
	t TB,
	list client.ObjectList,
	key client.ObjectKey,
	controller string,
	passes int,
	timeout time.Duration,
	check func(client.Object),
) (writes, completed int) {
	t.Helper()

	gvk, err := apiutil.GVKForObject(list, s.Scheme)
	if err != nil {
		t.Fatalf("resolve kind for %T: %v", list, err)
		return 0, 0
	}
	gvk.Kind = gvk.Kind[:len(gvk.Kind)-len("List")]
	read := func() uint64 {
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(gvk)
		if err := s.Client.Get(context.Background(), key, obj); err != nil {
			t.Fatalf("read %s %s: %v", gvk.Kind, key, err)
		}
		return resourceVersionOf(t, obj.GetResourceVersion())
	}
	seen := read()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w, err := s.Client.Watch(ctx, list.DeepCopyObject().(client.ObjectList),
		client.InNamespace(key.Namespace),
		client.MatchingFields{"metadata.name": key.Name},
		&client.ListOptions{Raw: &metav1.ListOptions{
			ResourceVersion: strconv.FormatUint(seen, 10),
		}})
	if err != nil {
		t.Fatalf("watch %s %s: %v", gvk.Kind, key, err)
		return 0, 0
	}
	defer w.Stop()

	opened := time.Now()
	done := func() int {
		n := 0
		for _, r := range s.Reconciles.InNamespace(key.Namespace) {
			if r.Controller == controller && !r.Gated && r.Request.NamespacedName == key &&
				r.Start.After(opened) && !r.End.IsZero() {
				n++
			}
		}
		return n
	}

	deadline := time.After(timeout)
	tick := time.NewTicker(reconcilePollInterval)
	defer tick.Stop()
	var fence uint64
	for fence == 0 || seen < fence {
		select {
		case ev, ok := <-w.ResultChan():
			if !ok {
				t.Fatalf("the watch on %s %s closed after %d writes", gvk.Kind, key, writes)
				return writes, completed
			}
			if ev.Type == watch.Error {
				t.Fatalf("the watch on %s %s failed: %v", gvk.Kind, key, ev.Object)
				return writes, completed
			}
			obj, ok := ev.Object.(client.Object)
			if !ok {
				continue
			}
			writes++
			seen = resourceVersionOf(t, obj.GetResourceVersion())
			check(obj)
		case <-tick.C:
			if fence == 0 {
				if completed = done(); completed >= passes {
					fence = read()
				}
			}
		case <-deadline:
			t.Fatalf("only %d of %d passes of %s over %s completed in %s",
				done(), passes, controller, key, timeout)
			return writes, completed
		}
	}
	return writes, completed
}

func resourceVersionOf(t TB, rv string) uint64 {
	t.Helper()
	n, err := strconv.ParseUint(rv, 10, 64)
	if err != nil {
		t.Fatalf("%v", fmt.Errorf("parse resourceVersion %q: %w", rv, err))
	}
	return n
}

// WritesOverPasses measures what controllers write when they reconcile state
// that has already converged. It opens a window, then rounds times calls
// trigger and waits until every controller in controllers has completed a pass
// of a request in ns that started after the call. It then waits for a moment
// when no reconcile in ns is in flight, so every counted pass has returned, and
// returns every write attempted in ns while the window was open, by any
// controller, rejected ones included.
//
// A converged controller that is not requeueing runs no pass at all, so an
// idle window proves nothing; trigger is what makes passes happen, typically by
// touching an annotation on the objects the controllers reconcile through a
// client the recorder does not wrap. Writes are attempts rather than accepted
// writes because an apply that changes nothing is accepted and moves no
// resourceVersion, which is exactly the write this measures.
func (s *Suite) WritesOverPasses(
	t TB,
	ns string,
	controllers []string,
	rounds int,
	timeout time.Duration,
	trigger func(round int),
) []Op {
	t.Helper()
	writes := s.Ops.attemptCursor(ns)
	deadline := time.Now().Add(timeout)
	completedSince := func(controller string, since time.Time) bool {
		for _, r := range s.Reconciles.InNamespace(ns) {
			if r.Controller == controller && !r.Gated && r.Start.After(since) && !r.End.IsZero() {
				return true
			}
		}
		return false
	}
	for round := range rounds {
		since := time.Now()
		trigger(round)
		for _, controller := range controllers {
			for !completedSince(controller, since) {
				if time.Now().After(deadline) {
					t.Fatalf("round %d: no pass of %s in %s completed within %s",
						round, controller, ns, timeout)
					return nil
				}
				time.Sleep(reconcilePollInterval)
			}
		}
	}
	for s.Reconciles.InFlight(ns) > 0 {
		if time.Now().After(deadline) {
			t.Fatalf("reconciles in %s still in flight after %s", ns, timeout)
			return nil
		}
		time.Sleep(reconcilePollInterval)
	}
	var ops []Op
	for {
		op, ok := writes.take()
		if !ok {
			return ops
		}
		ops = append(ops, op)
	}
}
