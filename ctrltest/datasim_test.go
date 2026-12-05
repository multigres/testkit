// SPDX-License-Identifier: Apache-2.0

package ctrltest

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/multigres/testkit/assert"
)

const foreignCondition corev1.PodConditionType = "example.com/foreign-ready"

// TestDataPlaneSimPreservesForeignPodConditions pins the sim to kubelet's
// behaviour: a condition another writer adds between the sim's List and its
// patch survives the patch. The hook lands that write in exactly that window,
// so the test is deterministic rather than a race it usually wins.
func TestDataPlaneSimPreservesForeignPodConditions(t *testing.T) {
	c := assert.NewAborting(t)

	scheme := runtime.NewScheme()
	c.NoError(clientgoscheme.AddToScheme(scheme), "add to scheme")

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "i"}}},
	}
	base := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(pod).
		WithStatusSubresource(&corev1.Pod{}).
		Build()

	var injected atomic.Bool
	cl := interceptor.NewClient(base, interceptor.Funcs{
		List: func(ctx context.Context, w client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if err := w.List(ctx, list, opts...); err != nil {
				return err
			}
			if _, ok := list.(*corev1.PodList); !ok || injected.Swap(true) {
				return nil
			}
			fresh := &corev1.Pod{}
			if err := w.Get(ctx, client.ObjectKeyFromObject(pod), fresh); err != nil {
				return err
			}
			fresh.Status.Conditions = append(fresh.Status.Conditions, corev1.PodCondition{
				Type:   foreignCondition,
				Status: corev1.ConditionTrue,
			})
			return w.Status().Update(ctx, fresh)
		},
	})

	NewDataPlaneSim(cl, time.Hour).tickPods(t.Context())

	c.True(injected.Load(), "the List hook never ran, so nothing was raced")
	got := &corev1.Pod{}
	c.NoError(base.Get(t.Context(), client.ObjectKeyFromObject(pod), got), "get pod")

	var foreign, ready bool
	for _, cond := range got.Status.Conditions {
		switch cond.Type {
		case foreignCondition:
			foreign = cond.Status == corev1.ConditionTrue
		case corev1.PodReady:
			ready = cond.Status == corev1.ConditionTrue
		}
	}
	c.True(ready, "the sim's own Ready condition did not land: %+v", got.Status.Conditions)
	c.True(
		foreign,
		"the sim's patch deleted a condition it does not own: %+v",
		got.Status.Conditions,
	)
}

// TestDataPlaneSimManualPodsAndClaimsLeavesThemAlone pins the option's
// promise: with ManualPodsAndClaims a sweep writes no pod status and binds no
// claim, while garbage collection in the same sweep still runs. The control
// half sweeps the same objects without the option and sees both written, so
// the first half is not passing because the sweep never reached them.
func TestDataPlaneSimManualPodsAndClaimsLeavesThemAlone(t *testing.T) {
	for _, manual := range []bool{true, false} {
		c := assert.NewAborting(t)
		scheme := runtime.NewScheme()
		c.NoError(clientgoscheme.AddToScheme(scheme), "add to scheme")

		owner := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: "gone", Namespace: "ns", UID: "u-gone"},
		}
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns"},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "i"}}},
		}
		pvc := &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: "claim", Namespace: "ns"},
		}
		dependent := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
			Name: "dep", Namespace: "ns",
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "v1", Kind: "ConfigMap", Name: owner.Name, UID: owner.UID,
			}},
		}}
		cl := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(pod, pvc, dependent).
			WithStatusSubresource(&corev1.Pod{}, &corev1.PersistentVolumeClaim{}).
			Build()
		sim := NewDataPlaneSimWithOptions(cl, time.Hour, DataPlaneSimOptions{
			GarbageCollection:   true,
			ManualPodsAndClaims: manual,
			WatchedKinds:        []client.ObjectList{&corev1.SecretList{}},
			RESTMapper:          gcMapper(),
		})
		sim.sweep(context.Background())

		gotPod := &corev1.Pod{}
		c.NoError(cl.Get(t.Context(), client.ObjectKeyFromObject(pod), gotPod), "get pod")
		gotPVC := &corev1.PersistentVolumeClaim{}
		c.NoError(cl.Get(t.Context(), client.ObjectKeyFromObject(pvc), gotPVC), "get claim")
		err := cl.Get(t.Context(), client.ObjectKeyFromObject(dependent), &corev1.Secret{})
		c.True(apierrors.IsNotFound(err), "manual=%v: garbage collection still deletes the "+
			"dependent of a gone owner, got %v", manual, err)
		if manual {
			c.Eq(corev1.PodPhase(""), gotPod.Status.Phase, "a manual pod gets no status")
			c.Eq(
				corev1.PersistentVolumeClaimPhase(""),
				gotPVC.Status.Phase,
				"a manual claim stays unbound",
			)
		} else {
			c.Eq(corev1.PodRunning, gotPod.Status.Phase, "control: the sweep reports the pod")
			c.Eq(corev1.ClaimBound, gotPVC.Status.Phase, "control: the sweep binds the claim")
		}
	}
}
