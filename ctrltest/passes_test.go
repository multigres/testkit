// SPDX-License-Identifier: Apache-2.0

package ctrltest

import (
	"context"
	"fmt"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/multigres/testkit/assert"
)

// TestWatchOverPassesSeesEveryWriteOfTheCountedPasses drives a controller
// that writes its object on every other pass, and stops after exactly the
// passes the watch counts. Every write of those passes must be seen, the last
// one included, although nothing happens after it to wake the watch and the
// check is slow enough that writes are still queued when the last pass
// completes: the fence, not a delay, is what ends the window.
func TestWatchOverPassesSeesEveryWriteOfTheCountedPasses(t *testing.T) {
	c := assert.NewAborting(t)

	ns := shared.Namespace(t)
	cm := createProbeConfigMap(t, ns, "passes")
	key := client.ObjectKeyFromObject(cm)

	const passes = 10
	pass := 0
	stub := &stubReconciler{
		fn: func(ctx context.Context, _ reconcile.Request) (reconcile.Result, error) {
			pass++
			if pass%2 == 0 {
				return reconcile.Result{}, nil
			}
			patch := client.RawPatch(types.MergePatchType,
				fmt.Appendf(nil, `{"data":{"tick":"%d"}}`, pass))
			return reconcile.Result{}, shared.Client.Patch(ctx, cm.DeepCopy(), patch)
		},
	}
	wrapped := shared.Reconciles.Wrap("passes-probe", stub)
	go func() {
		// Late enough that the watch is open before the first pass.
		time.Sleep(500 * time.Millisecond)
		for range passes {
			if _, err := wrapped.Reconcile(
				context.Background(), reconcile.Request{NamespacedName: key},
			); err != nil {
				t.Errorf("pass: %v", err)
				return
			}
		}
	}()

	var ticks []string
	writes, completed := shared.WatchOverPasses(t, &corev1.ConfigMapList{}, key,
		"passes-probe", passes, 30*time.Second, func(obj client.Object) {
			ticks = append(ticks, obj.(*corev1.ConfigMap).Data["tick"])
			// A slow check leaves writes queued on the watch when the last
			// pass completes, which is when the fence has to keep reading.
			time.Sleep(100 * time.Millisecond)
		})
	c.Eq(passes, completed, "passes counted")
	c.Eq(passes/2, writes, "writes seen")
	c.EqDiff([]string{"1", "3", "5", "7", "9"}, ticks, "the writes, the last included")
}

// readHook runs beforeRead once, just before the first Get through it.
type readHook struct {
	client.WithWatch
	beforeRead func()
}

func (h *readHook) Get(
	ctx context.Context,
	key client.ObjectKey,
	obj client.Object,
	opts ...client.GetOption,
) error {
	if f := h.beforeRead; f != nil {
		h.beforeRead = nil
		f()
	}
	return h.WithWatch.Get(ctx, key, obj, opts...)
}

// TestWatchOverPassesCountsOnlyPassesAfterItOpens runs ten writing passes
// while the window is opening, just before its first read, and ten more once
// it is open. The first ten wrote before the watch began, so counting them
// would end the window with their writes unseen: only the later ten may
// count, and all of their writes must be seen.
func TestWatchOverPassesCountsOnlyPassesAfterItOpens(t *testing.T) {
	c := assert.NewAborting(t)

	ns := shared.Namespace(t)
	cm := createProbeConfigMap(t, ns, "passes-boundary")
	key := client.ObjectKeyFromObject(cm)

	pass := 0
	stub := &stubReconciler{
		fn: func(ctx context.Context, _ reconcile.Request) (reconcile.Result, error) {
			pass++
			patch := client.RawPatch(types.MergePatchType,
				fmt.Appendf(nil, `{"data":{"tick":"%d"}}`, pass))
			return reconcile.Result{}, shared.Client.Patch(ctx, cm.DeepCopy(), patch)
		},
	}
	wrapped := shared.Reconciles.Wrap("passes-boundary", stub)
	run := func() {
		for range 10 {
			if _, err := wrapped.Reconcile(
				context.Background(), reconcile.Request{NamespacedName: key},
			); err != nil {
				t.Errorf("pass: %v", err)
				return
			}
		}
	}
	local := *shared
	local.Client = &readHook{WithWatch: shared.Client, beforeRead: func() {
		run()
		go func() {
			// Late enough that the window is open.
			time.Sleep(500 * time.Millisecond)
			run()
		}()
	}}

	var ticks []string
	writes, completed := local.WatchOverPasses(t, &corev1.ConfigMapList{}, key,
		"passes-boundary", 10, 30*time.Second, func(obj client.Object) {
			ticks = append(ticks, obj.(*corev1.ConfigMap).Data["tick"])
		})
	c.Eq(10, completed, "passes counted")
	c.Eq(10, writes, "writes seen")
	c.EqDiff([]string{"11", "12", "13", "14", "15", "16", "17", "18", "19", "20"}, ticks,
		"the writes of the counted passes")
}
