package informer

import (
	"context"
	"errors"
	"testing"
	"time"

	tokenv1alpha1 "github.com/pladd/token-lifetime-filtering-webhook/api/v1alpha1"
	"github.com/pladd/token-lifetime-filtering-webhook/pkg/policy"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/cache"
)

func object(name, max string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": tokenv1alpha1.Group + "/" + tokenv1alpha1.Version, "kind": "TokenLifetimePolicy",
		"metadata": map[string]interface{}{"name": name},
		"spec":     map[string]interface{}{"maxExpiration": max, "onExceed": "Mutate"},
	}}
}

func eventually(t *testing.T, description string, check func() bool) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if check() {
			return
		}
		select {
		case <-deadline.C:
			t.Fatal("timed out: " + description)
		case <-ticker.C:
		}
	}
}

func TestRunLifecycle(t *testing.T) {
	client := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{policyGVR: "TokenLifetimePolicyList"}, object("cluster", "1h"))
	listStarted, releaseList, watching := make(chan struct{}), make(chan struct{}), make(chan struct{})
	client.PrependReactor("list", "tokenlifetimepolicies", func(a ktesting.Action) (bool, runtime.Object, error) {
		close(listStarted)
		<-releaseList
		return false, nil, nil
	})
	w := watch.NewRaceFreeFake()
	client.PrependWatchReactor("tokenlifetimepolicies", func(a ktesting.Action) (bool, watch.Interface, error) { close(watching); return true, w, nil })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Always release the fake list, including when an assertion fails.
	released := false
	defer func() {
		if !released {
			close(releaseList)
		}
	}()
	store := policy.NewStore()
	synced := Run(ctx, client, store)
	select {
	case <-listStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("list never started")
	}
	if synced() || store.Get() != nil {
		t.Fatal("cache ready before initial list")
	}
	close(releaseList)
	released = true
	eventually(t, "initial policy and cache sync", func() bool { p := store.Get(); return synced() && p != nil && p.Spec.MaxExpiration == "1h" })
	select {
	case <-watching:
	case <-time.After(5 * time.Second):
		t.Fatal("watch never started")
	}
	w.Modify(object("cluster", "2h"))
	eventually(t, "policy update", func() bool { p := store.Get(); return p != nil && p.Spec.MaxExpiration == "2h" })
	w.Add(object("other", "9h"))
	// A following singleton update serves as a barrier after the ignored object.
	w.Modify(object("cluster", "3h"))
	eventually(t, "singleton survives other object", func() bool { p := store.Get(); return p != nil && p.Spec.MaxExpiration == "3h" })
	w.Delete(object("cluster", "3h"))
	eventually(t, "policy deletion", func() bool { return store.Get() == nil })
	w.Add(object("cluster", "4h"))
	eventually(t, "policy recreation", func() bool { p := store.Get(); return p != nil && p.Spec.MaxExpiration == "4h" })
	cancel()
	eventually(t, "watch stopped on cancellation", w.IsStopped)
}

func TestInformerObjectHandling(t *testing.T) {
	store := policy.NewStore()
	store.Upsert(&tokenv1alpha1.TokenLifetimePolicy{ObjectMeta: metav1.ObjectMeta{Name: "cluster"}, Spec: tokenv1alpha1.TokenLifetimePolicySpec{MaxExpiration: "1h"}})
	malformed := object("cluster", "2h")
	malformed.Object["spec"] = map[string]interface{}{"maxExpiration": true}
	for _, bad := range []interface{}{nil, 42, &metav1.Status{}, cache.DeletedFinalStateUnknown{Obj: 42}, malformed, object("other", "9h")} {
		upsert(store, bad)
		if got := store.Get(); got == nil || got.Spec.MaxExpiration != "1h" {
			t.Fatalf("malformed object changed policy: %+v", got)
		}
	}
	for _, obj := range []interface{}{object("cluster", "2h"), cache.DeletedFinalStateUnknown{Obj: object("cluster", "2h")}} {
		got, err := toUnstructured(obj)
		if err != nil || got.GetName() != "cluster" {
			t.Fatalf("conversion: %v, %v", got, err)
		}
	}
	if _, err := toUnstructured(cache.DeletedFinalStateUnknown{Obj: 42}); err == nil {
		t.Fatal("accepted invalid tombstone")
	}
}

func TestDeletionTombstones(t *testing.T) {
	store := policy.NewStore()
	store.Upsert(&tokenv1alpha1.TokenLifetimePolicy{ObjectMeta: metav1.ObjectMeta{Name: "cluster"}})
	for _, bad := range []interface{}{nil, 42, cache.DeletedFinalStateUnknown{Obj: 42}, cache.DeletedFinalStateUnknown{Obj: object("other", "1h")}} {
		remove(store, bad)
		if store.Get() == nil {
			t.Fatal("invalid or unrelated deletion cleared singleton")
		}
	}
	remove(store, cache.DeletedFinalStateUnknown{Key: "cluster", Obj: object("cluster", "1h")})
	if store.Get() != nil {
		t.Fatal("singleton tombstone did not clear policy")
	}
}

func TestListFailureDoesNotSync(t *testing.T) {
	client := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{policyGVR: "TokenLifetimePolicyList"})
	attempted := make(chan struct{}, 1)
	client.PrependReactor("list", "tokenlifetimepolicies", func(a ktesting.Action) (bool, runtime.Object, error) {
		select {
		case attempted <- struct{}{}:
		default:
		}
		return true, nil, errors.New("list unavailable")
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	synced := Run(ctx, client, policy.NewStore())
	select {
	case <-attempted:
	case <-time.After(5 * time.Second):
		t.Fatal("list never attempted")
	}
	if synced() {
		t.Fatal("failed list marked cache synced")
	}
}

func TestWatchRecovery(t *testing.T) {
	for _, scenario := range []string{"reconnect", "expired update", "expired deletion"} {
		t.Run(scenario, func(t *testing.T) {
			initial := object("cluster", "1h")
			initial.SetResourceVersion("1")
			client := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{policyGVR: "TokenLifetimePolicyList"}, initial)
			watches := make(chan *watch.RaceFreeFakeWatcher, 10)
			client.PrependWatchReactor("tokenlifetimepolicies", func(ktesting.Action) (bool, watch.Interface, error) {
				w := watch.NewRaceFreeFake()
				watches <- w
				return true, w, nil
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			store := policy.NewStore()
			synced := Run(ctx, client, store)
			nextWatch := func() *watch.RaceFreeFakeWatcher {
				t.Helper()
				select {
				case w := <-watches:
					return w
				case <-time.After(10 * time.Second):
					t.Fatal("watch did not connect")
					return nil
				}
			}
			first := nextWatch()
			eventually(t, "initial sync", func() bool { p := store.Get(); return synced() && p != nil && p.Spec.MaxExpiration == "1h" })
			// An event establishes progress before closing the watch, avoiding
			// the client's separate handling of empty, very short watches.
			first.Modify(initial)
			updated := object("cluster", "2h")
			updated.SetResourceVersion("2")
			switch scenario {
			case "reconnect":
				first.Stop()
			case "expired update":
				if err := client.Tracker().Update(policyGVR, updated, ""); err != nil {
					t.Fatal(err)
				}
				first.Error(&metav1.Status{Reason: metav1.StatusReasonExpired, Code: 410})
			case "expired deletion":
				if err := client.Tracker().Delete(policyGVR, "", "cluster"); err != nil {
					t.Fatal(err)
				}
				first.Error(&metav1.Status{Reason: metav1.StatusReasonExpired, Code: 410})
			}
			second := nextWatch()
			if scenario == "reconnect" {
				second.Modify(updated)
			}
			eventually(t, "policy after watch recovery", func() bool {
				p := store.Get()
				if scenario == "expired deletion" {
					return p == nil
				}
				return p != nil && p.Spec.MaxExpiration == "2h"
			})
			decision, err := policy.Evaluate("default", 5400, store.Get())
			if err != nil || decision.Action != policy.ActionAllow {
				t.Fatalf("recovered policy not enforced: %+v, %v", decision, err)
			}
			// Readiness remains synced after recovery; it is not a watch-freshness signal.
			if !synced() {
				t.Fatal("lost initial sync state")
			}
			cancel()
			eventually(t, "reconnected watch stopped", second.IsStopped)
		})
	}
}
