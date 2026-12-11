package workflow_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/yaml"
)

func repositoryRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "../.."))
}

func readWorkload(t *testing.T) (*appsv1.Deployment, *corev1.Service) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repositoryRoot(), "config/deploy/manifests.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	var deployment *appsv1.Deployment
	var service *corev1.Service
	for {
		var raw json.RawMessage
		if err = decoder.Decode(&raw); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		var kind struct{ Kind string }
		if err = json.Unmarshal(raw, &kind); err != nil {
			t.Fatal(err)
		}
		var target interface{}
		switch kind.Kind {
		case "Namespace":
			target = &corev1.Namespace{}
		case "ServiceAccount":
			target = &corev1.ServiceAccount{}
		case "ClusterRole":
			target = &rbacv1.ClusterRole{}
		case "ClusterRoleBinding":
			target = &rbacv1.ClusterRoleBinding{}
		case "Service":
			service = &corev1.Service{}
			target = service
		case "Deployment":
			deployment = &appsv1.Deployment{}
			target = deployment
		case "PodDisruptionBudget":
			target = &policyv1.PodDisruptionBudget{}
		default:
			t.Fatalf("unexpected workload kind %q", kind.Kind)
		}
		strict := json.NewDecoder(bytes.NewReader(raw))
		strict.DisallowUnknownFields()
		if err = strict.Decode(target); err != nil {
			t.Fatalf("invalid %s fields: %v", kind.Kind, err)
		}
	}
	if deployment == nil || service == nil {
		t.Fatal("missing Deployment or Service")
	}
	return deployment, service
}

func validateWorkload(deployment *appsv1.Deployment, service *corev1.Service) error {
	names := map[string]corev1.ContainerPort{}
	pod := deployment.Spec.Template.Spec
	for _, container := range pod.Containers {
		numbers := map[string]bool{}
		local := map[string]bool{}
		for _, port := range container.Ports {
			protocol := port.Protocol
			if protocol == "" {
				protocol = corev1.ProtocolTCP
			}
			key := fmt.Sprintf("%d/%s", port.ContainerPort, protocol)
			if numbers[key] {
				return fmt.Errorf("duplicate container port %s", key)
			}
			numbers[key] = true
			if port.Name != "" {
				if _, exists := names[port.Name]; exists {
					return fmt.Errorf("duplicate port name %s", port.Name)
				}
				names[port.Name] = port
				local[port.Name] = true
			}
		}
		for name, probe := range map[string]*corev1.Probe{"readiness": container.ReadinessProbe, "liveness": container.LivenessProbe} {
			if probe == nil || probe.HTTPGet == nil {
				return fmt.Errorf("missing %s HTTP probe", name)
			}
			target := probe.HTTPGet.Port
			if target.Type == intstr.String && !local[target.StrVal] {
				return fmt.Errorf("%s probe references unknown port %s", name, target.StrVal)
			}
			if target.Type == intstr.Int {
				found := false
				for _, p := range container.Ports {
					found = found || p.ContainerPort == target.IntVal
				}
				if !found {
					return fmt.Errorf("%s probe references undeclared numeric port", name)
				}
			}
			if probe.HTTPGet.Scheme != corev1.URISchemeHTTPS {
				return fmt.Errorf("%s probe is not HTTPS", name)
			}
		}
	}
	if service.Namespace != deployment.Namespace {
		return fmt.Errorf("Service namespace differs from workload")
	}
	for key, value := range service.Spec.Selector {
		if deployment.Spec.Template.Labels[key] != value {
			return fmt.Errorf("Service selector does not match pods")
		}
	}
	if len(service.Spec.Selector) == 0 || len(service.Spec.Ports) == 0 {
		return fmt.Errorf("Service has no selector or ports")
	}
	for _, port := range service.Spec.Ports {
		if port.TargetPort.Type == intstr.String {
			p, found := names[port.TargetPort.StrVal]
			if !found {
				return fmt.Errorf("Service targetPort %s is not declared", port.TargetPort.StrVal)
			}
			a, b := port.Protocol, p.Protocol
			if a == "" {
				a = corev1.ProtocolTCP
			}
			if b == "" {
				b = corev1.ProtocolTCP
			}
			if a != b {
				return fmt.Errorf("Service and container protocols differ")
			}
		} else {
			found := false
			for _, container := range pod.Containers {
				for _, p := range container.Ports {
					found = found || p.ContainerPort == port.TargetPort.IntVal
				}
			}
			if !found {
				return fmt.Errorf("Service numeric targetPort is not declared")
			}
		}
	}
	return nil
}

func TestWorkloadManifest(t *testing.T) {
	deployment, service := readWorkload(t)
	if err := validateWorkload(deployment, service); err != nil {
		t.Fatal(err)
	}
	if len(deployment.Spec.Template.Spec.Containers) != 1 {
		t.Fatal("local deploy image substitution expects a single container")
	}
	if got := deployment.Spec.Template.Spec.Containers[0].ImagePullPolicy; got != corev1.PullAlways {
		t.Fatalf("same-tag redeployment needs Always, got %s", got)
	}
}

func TestManifestValidationRejectsPortRegressions(t *testing.T) {
	for _, name := range []string{"duplicate port", "missing Service target", "missing probe port"} {
		t.Run(name, func(t *testing.T) {
			d, s := readWorkload(t)
			switch name {
			case "duplicate port":
				p := d.Spec.Template.Spec.Containers[0].Ports[0]
				p.Name = "metrics"
				d.Spec.Template.Spec.Containers[0].Ports = append(d.Spec.Template.Spec.Containers[0].Ports, p)
			case "missing Service target":
				s.Spec.Ports[0].TargetPort = intstr.FromString("missing")
			case "missing probe port":
				d.Spec.Template.Spec.Containers[0].ReadinessProbe.HTTPGet.Port = intstr.FromString("missing")
			}
			if err := validateWorkload(d, s); err == nil {
				t.Fatal("invalid manifest was accepted")
			}
		})
	}
}

func TestWebhookManifest(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repositoryRoot(), "config/webhook/manifests.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := yaml.ToJSON(data)
	if err != nil {
		t.Fatal(err)
	}
	var webhook admissionv1.MutatingWebhookConfiguration
	strict := json.NewDecoder(bytes.NewReader(raw))
	strict.DisallowUnknownFields()
	if err = strict.Decode(&webhook); err != nil {
		t.Fatal(err)
	}
	deployment, service := readWorkload(t)
	if len(webhook.Webhooks) != 1 {
		t.Fatal("expected one admission webhook")
	}
	entry := webhook.Webhooks[0]
	if entry.FailurePolicy == nil || *entry.FailurePolicy != admissionv1.Fail {
		t.Fatal("webhook must fail closed")
	}
	ref := entry.ClientConfig.Service
	if ref == nil || ref.Name != service.Name || ref.Namespace != deployment.Namespace || ref.Port == nil || *ref.Port != service.Spec.Ports[0].Port {
		t.Fatal("webhook Service reference does not match workload")
	}
}
