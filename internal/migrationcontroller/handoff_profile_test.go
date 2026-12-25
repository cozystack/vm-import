package migrationcontroller

import (
	"context"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	migrationv1alpha1 "github.com/cozystack/vm-import/api/migration/v1alpha1"
)

// The profile must be present even when nobody chose one: an absent value
// makes the chart apply its default, which rejects a VM below 2Gi of memory.
func TestCreateVMInstanceAlwaysSetsInstanceProfile(t *testing.T) {
	for _, profile := range []string{"", "windows.11"} {
		t.Run("profile="+profile, func(t *testing.T) {
			s := runtime.NewScheme()
			if err := migrationv1alpha1.AddToScheme(s); err != nil {
				t.Fatal(err)
			}
			s.AddKnownTypeWithName(vmInstanceGVK, &unstructured.Unstructured{})
			c := clientfake.NewClientBuilder().WithScheme(s).Build()
			r := &VMImportTaskReconciler{Client: c}
			task := &migrationv1alpha1.VMImportTask{}
			task.Name, task.Namespace, task.UID = "t", "ns", "uid"
			req := &migrationv1alpha1.VMImportRequest{ID: "vm-1", InstanceProfile: profile}
			vm := &unstructured.Unstructured{Object: map[string]any{}}
			if err := r.createVMInstance(context.Background(), task, req, "web", vm, []string{"d"}); err != nil {
				t.Fatal(err)
			}
			got := newObject(vmInstanceGVK)
			if err := c.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "web"}, got); err != nil {
				t.Fatal(err)
			}
			value, found, err := unstructured.NestedString(got.Object, "spec", "instanceProfile")
			if err != nil || !found || value != profile {
				t.Errorf("instanceProfile = %q, found %v, err %v; want %q", value, found, err, profile)
			}
		})
	}
}

// The network of a VM cannot change on cozyplane, so the instance has to be
// created in it.
func TestCreateVMInstanceSetsNetworks(t *testing.T) {
	s := runtime.NewScheme()
	if err := migrationv1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	s.AddKnownTypeWithName(vmInstanceGVK, &unstructured.Unstructured{})
	c := clientfake.NewClientBuilder().WithScheme(s).Build()
	r := &VMImportTaskReconciler{Client: c}
	task := &migrationv1alpha1.VMImportTask{}
	task.Name, task.Namespace, task.UID = "t", "ns", "uid"
	req := &migrationv1alpha1.VMImportRequest{
		ID:             "vm-1",
		PrimaryNetwork: &migrationv1alpha1.VMImportNetwork{Name: "frontend"},
		Networks:       []migrationv1alpha1.VMImportNetwork{{Name: "backend"}},
	}
	vm := &unstructured.Unstructured{Object: map[string]any{}}
	if err := r.createVMInstance(t.Context(), task, req, "web", vm, []string{"d"}); err != nil {
		t.Fatal(err)
	}
	got := newObject(vmInstanceGVK)
	if err := c.Get(t.Context(), types.NamespacedName{Namespace: "ns", Name: "web"}, got); err != nil {
		t.Fatal(err)
	}
	primary, _, err := unstructured.NestedString(got.Object, "spec", "primaryNetwork", "name")
	if err != nil || primary != "frontend" {
		t.Errorf("primaryNetwork.name = %q, err %v", primary, err)
	}
	networks, _, err := unstructured.NestedSlice(got.Object, "spec", "networks")
	if err != nil || len(networks) != 1 || networks[0].(map[string]any)["name"] != "backend" {
		t.Errorf("networks = %v, err %v", networks, err)
	}
}
