package v1alpha1_test

import (
	"reflect"
	"testing"

	api "github.com/pladd/token-lifetime-filtering-webhook/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/runtime/serializer"
)

func TestSchemeSerialization(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := api.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if api.Kind("TokenLifetimePolicy") != (schema.GroupKind{Group: api.Group, Kind: "TokenLifetimePolicy"}) || api.Resource("tokenlifetimepolicies") != (schema.GroupResource{Group: api.Group, Resource: "tokenlifetimepolicies"}) {
		t.Fatal("API helpers returned incorrect group mappings")
	}
	pol := api.TokenLifetimePolicy{
		TypeMeta:   metav1.TypeMeta{APIVersion: api.GroupVersion.String(), Kind: "TokenLifetimePolicy"},
		ObjectMeta: metav1.ObjectMeta{Name: "cluster", Labels: map[string]string{"owner": "test"}},
		Spec:       api.TokenLifetimePolicySpec{MaxExpiration: "30d12h", OnExceed: api.OnExceedDeny, ExemptNamespaces: []string{"openshift*", "kube-*"}},
	}
	codecs := serializer.NewCodecFactory(scheme)
	for _, object := range []runtime.Object{&pol, &api.TokenLifetimePolicyList{
		TypeMeta: metav1.TypeMeta{APIVersion: api.GroupVersion.String(), Kind: "TokenLifetimePolicyList"},
		ListMeta: metav1.ListMeta{ResourceVersion: "42"}, Items: []api.TokenLifetimePolicy{pol},
	}} {
		t.Run(reflect.TypeOf(object).Elem().Name(), func(t *testing.T) {
			gvk := object.GetObjectKind().GroupVersionKind()
			created, err := scheme.New(gvk)
			if err != nil || reflect.TypeOf(created) != reflect.TypeOf(object) {
				t.Fatalf("unregistered kind %s: %T, %v", gvk, created, err)
			}
			encoded, err := runtime.Encode(codecs.LegacyCodec(api.GroupVersion), object)
			if err != nil {
				t.Fatal(err)
			}
			decoded, gotGVK, err := codecs.UniversalDeserializer().Decode(encoded, nil, nil)
			if err != nil || gotGVK == nil || *gotGVK != gvk || !reflect.DeepEqual(decoded, object) {
				t.Fatalf("API round trip changed object: got %#v (%v), want %#v; error %v", decoded, gotGVK, object, err)
			}
		})
	}
}

func TestDeepCopyIsolation(t *testing.T) {
	remaining := int64(3)
	original := &api.TokenLifetimePolicyList{
		ListMeta: metav1.ListMeta{RemainingItemCount: &remaining},
		Items: []api.TokenLifetimePolicy{{
			ObjectMeta: metav1.ObjectMeta{Name: "cluster", Labels: map[string]string{"owner": "original"}},
			Spec:       api.TokenLifetimePolicySpec{ExemptNamespaces: []string{"openshift*"}},
		}},
	}
	for _, clone := range []*api.TokenLifetimePolicyList{original.DeepCopy(), original.DeepCopyObject().(*api.TokenLifetimePolicyList)} {
		if !reflect.DeepEqual(clone, original) {
			t.Fatal("deep copy lost list fields")
		}
		*clone.RemainingItemCount = 99
		clone.Items[0].Labels["owner"] = "changed"
		clone.Items[0].Spec.ExemptNamespaces[0] = "*"
		if *original.RemainingItemCount != 3 || original.Items[0].Labels["owner"] != "original" || original.Items[0].Spec.ExemptNamespaces[0] != "openshift*" {
			t.Fatal("list copy shares mutable fields")
		}
	}
	policyCopy := original.Items[0].DeepCopyObject().(*api.TokenLifetimePolicy)
	policyCopy.Labels["owner"] = "changed"
	specCopy := original.Items[0].Spec.DeepCopy()
	specCopy.ExemptNamespaces[0] = "*"
	if original.Items[0].Labels["owner"] != "original" || original.Items[0].Spec.ExemptNamespaces[0] != "openshift*" {
		t.Fatal("policy/spec copy shares mutable fields")
	}
	for _, items := range [][]api.TokenLifetimePolicy{nil, {}} {
		list := &api.TokenLifetimePolicyList{Items: items}
		if !reflect.DeepEqual(list, list.DeepCopy()) {
			t.Fatal("copy changed nil/empty list distinction")
		}
	}
	var pol *api.TokenLifetimePolicy
	var list *api.TokenLifetimePolicyList
	var spec *api.TokenLifetimePolicySpec
	var status *api.TokenLifetimePolicyStatus
	if pol.DeepCopy() != nil || pol.DeepCopyObject() != nil || list.DeepCopy() != nil || list.DeepCopyObject() != nil || spec.DeepCopy() != nil || status.DeepCopy() != nil {
		t.Fatal("nil receiver copy should be nil")
	}
	value := &api.TokenLifetimePolicyStatus{}
	if !reflect.DeepEqual(value, value.DeepCopy()) {
		t.Fatal("status copy changed value")
	}
}
