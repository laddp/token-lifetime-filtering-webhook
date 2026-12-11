package webhook_test

import (
	"encoding/json"
	"runtime"
	"sync"
	"testing"

	tokenv1alpha1 "github.com/pladd/token-lifetime-filtering-webhook/api/v1alpha1"
	"github.com/pladd/token-lifetime-filtering-webhook/pkg/policy"
	"github.com/pladd/token-lifetime-filtering-webhook/pkg/webhook"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestConcurrentAdmissionAndPolicyUpdates(t *testing.T) {
	store := policy.NewStore()
	h := &webhook.Handler{Store: store}
	// Correlate mode and maximum: reading fields from different snapshots
	// could deny with 2h or mutate to 1h, neither of which is a valid result.
	denyPolicy := &tokenv1alpha1.TokenLifetimePolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster"},
		Spec:       tokenv1alpha1.TokenLifetimePolicySpec{MaxExpiration: "1h", OnExceed: tokenv1alpha1.OnExceedDeny},
	}
	mutatePolicy := denyPolicy.DeepCopy()
	mutatePolicy.Spec.MaxExpiration = "2h"
	mutatePolicy.Spec.OnExceed = tokenv1alpha1.OnExceedMutate
	start := make(chan struct{})
	stopUpdates, updatesDone := make(chan struct{}), make(chan struct{})
	var workers sync.WaitGroup
	go func() {
		defer close(updatesDone)
		<-start
		for {
			select {
			case <-stopUpdates:
				return
			default:
			}
			store.Upsert(denyPolicy)
			runtime.Gosched()
			store.Upsert(mutatePolicy)
			runtime.Gosched()
			store.Delete("cluster")
			runtime.Gosched()
		}
	}()
	for worker := 0; worker < 4; worker++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			for i := 0; i < 100; i++ {
				response := post(t, h, reviewFor("default", "builder", int64ptr(10800))).Response
				if !response.Allowed {
					if response.Result == nil || response.Result.Message != "requested 3h (10800s) exceeds max 1h (3600s)" || len(response.Patch) != 0 {
						t.Errorf("inconsistent denial: %+v", response)
					}
				} else if len(response.Patch) != 0 {
					var ops []struct {
						Op, Path string
						Value    int64
					}
					if err := json.Unmarshal(response.Patch, &ops); err != nil || len(ops) != 1 || ops[0].Value != 7200 || response.Result == nil || response.Result.Message != "requested 3h (10800s) exceeds max 2h (7200s); mutating to max" {
						t.Errorf("inconsistent mutation: %+v, patch %s, error %v", response, response.Patch, err)
					}
				} else if response.Result != nil {
					t.Errorf("unexpected result for no-policy allowance: %+v", response.Result)
				}
			}
		}()
	}
	close(start)
	workers.Wait()
	close(stopUpdates)
	<-updatesDone
}
