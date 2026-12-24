// SPDX-License-Identifier: Apache-2.0

package migrationcontroller

import (
	"encoding/json"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	migrationv1alpha1 "github.com/cozystack/vm-import/api/migration/v1alpha1"
)

// A guest's network settings may name the MAC it had, so the created VM takes
// the address of the source's first adapter unless the task names another.
func TestCreateVMInstanceSetsMACAddress(t *testing.T) {
	for name, tc := range map[string]struct {
		source, requested, want string
	}{
		"source":              {source: "00:50:56:AB:00:01", want: "00:50:56:ab:00:01"},
		"requested wins":      {source: "00:50:56:ab:00:01", requested: "00:50:56:ab:00:02", want: "00:50:56:ab:00:02"},
		"no adapter":          {},
		"group address":       {source: "01:50:56:ab:00:01"},
		"all zeros":           {source: "00:00:00:00:00:00"},
		"not an address":      {source: "unknown"},
		"longer than 48 bits": {source: "00:50:56:ab:00:01:02:03"},
	} {
		t.Run(name, func(t *testing.T) {
			s := runtime.NewScheme()
			if err := migrationv1alpha1.AddToScheme(s); err != nil {
				t.Fatal(err)
			}
			s.AddKnownTypeWithName(vmInstanceGVK, &unstructured.Unstructured{})
			c := clientfake.NewClientBuilder().WithScheme(s).Build()
			r := &VMImportTaskReconciler{Client: c}
			task := &migrationv1alpha1.VMImportTask{}
			task.Name, task.Namespace, task.UID = "t", "ns", "uid"
			req := &migrationv1alpha1.VMImportRequest{ID: "vm-1", MACAddress: tc.requested}

			vm := &unstructured.Unstructured{Object: map[string]any{}}
			if tc.source != "" {
				interfaces := []any{
					map[string]any{"name": "net-0", "macAddress": tc.source},
					map[string]any{"name": "net-1", "macAddress": "00:50:56:ab:00:99"},
				}
				if err := unstructured.SetNestedSlice(vm.Object, interfaces,
					"spec", "template", "spec", "domain", "devices", "interfaces"); err != nil {
					t.Fatal(err)
				}
			}
			if err := r.createVMInstance(t.Context(), task, req, "web", vm, []string{"d"}); err != nil {
				t.Fatal(err)
			}

			got := newObject(vmInstanceGVK)
			if err := c.Get(t.Context(), types.NamespacedName{Namespace: "ns", Name: "web"}, got); err != nil {
				t.Fatal(err)
			}
			mac, found, err := unstructured.NestedString(got.Object, "spec", "macAddress")
			if err != nil || mac != tc.want || found != (tc.want != "") {
				t.Errorf("macAddress = %q, found %v, err %v; want %q", mac, found, err, tc.want)
			}
		})
	}
}

// The list names the address the import would use: the first adapter's.
func TestPublishedVMNamesTheMACAddress(t *testing.T) {
	var vm inventoryVM
	record := `{"id":"vm-1","nics":[{"mac":"00:50:56:AB:00:01","order":0},{"mac":"00:50:56:ab:00:02","order":1}]}`
	if err := json.Unmarshal([]byte(record), &vm); err != nil {
		t.Fatal(err)
	}
	if got := publishedVM(&vm).MACAddress; got != "00:50:56:ab:00:01" {
		t.Errorf("macAddress = %q", got)
	}
	if got := publishedVM(&inventoryVM{}).MACAddress; got != "" {
		t.Errorf("macAddress of a VM without adapters = %q", got)
	}
}
