package policy_test

import (
	"fmt"
	tokenv1alpha1 "github.com/pladd/token-lifetime-filtering-webhook/api/v1alpha1"
	"github.com/pladd/token-lifetime-filtering-webhook/pkg/policy"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sync"
	"testing"
)

func TestStoreCopyIsolation(t *testing.T) {
	s := policy.NewStore()
	p := &tokenv1alpha1.TokenLifetimePolicy{ObjectMeta: metav1.ObjectMeta{Name: "cluster", Labels: map[string]string{"a": "original"}}, Spec: tokenv1alpha1.TokenLifetimePolicySpec{MaxExpiration: "1h", ExemptNamespaces: []string{"original"}}}
	s.Upsert(p)
	p.Labels["a"] = "changed"
	p.Spec.MaxExpiration = "2h"
	p.Spec.ExemptNamespaces[0] = "changed"
	check := func() {
		t.Helper()
		got := s.Get()
		if got == nil || got.Labels["a"] != "original" || got.Spec.MaxExpiration != "1h" || got.Spec.ExemptNamespaces[0] != "original" {
			t.Fatalf("stored policy mutated: %+v", got)
		}
	}
	check()
	got := s.Get()
	got.Labels["a"] = "changed"
	got.Spec.MaxExpiration = "3h"
	got.Spec.ExemptNamespaces[0] = "changed"
	check()
	s.Upsert(nil)
	s.Delete("other")
	check()
}

func TestStoreConcurrentAccess(t *testing.T) {
	s := policy.NewStore()
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				s.Upsert(&tokenv1alpha1.TokenLifetimePolicy{ObjectMeta: metav1.ObjectMeta{Name: "cluster"}, Spec: tokenv1alpha1.TokenLifetimePolicySpec{MaxExpiration: "1h", ExemptNamespaces: []string{fmt.Sprint(id)}}})
				if p := s.Get(); p != nil {
					p.Spec.ExemptNamespaces[0] = "caller mutation"
					if p.Spec.MaxExpiration != "1h" {
						t.Error("partial policy read")
					}
				}
				if i%3 == 0 {
					s.Delete("cluster")
				}
			}
		}(worker)
	}
	wg.Wait()
	s.Upsert(&tokenv1alpha1.TokenLifetimePolicy{ObjectMeta: metav1.ObjectMeta{Name: "cluster"}})
	if s.Get() == nil {
		t.Fatal("store unusable after concurrent access")
	}
}
