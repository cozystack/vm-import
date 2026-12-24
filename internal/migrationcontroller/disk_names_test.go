// SPDX-License-Identifier: Apache-2.0

package migrationcontroller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	migrationv1alpha1 "github.com/cozystack/vm-import/api/migration/v1alpha1"
)

func copiedClaim(name, source string) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
		Name: name, Namespace: "tenant-foo",
		Annotations: map[string]string{diskSourceAnnotation: source},
	}}
}

// Forklift may order the volumes differently from the source's disks, and the
// source may have gained a snapshot since the copy. Names must follow the
// backing file through both, and survive the claims being replaced.
func TestDiskNamesFollowTheBackingFile(t *testing.T) {
	inventory := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id": "vm-1", "disks": [
			{"key": 2000, "file": "[ds] web/web-000001.vmdk"},
			{"key": 2001, "file": "[ds] web/web_1-000001.vmdk"}]}`))
	}))
	defer inventory.Close()
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("t"), 0o600); err != nil {
		t.Fatal(err)
	}

	s := testScheme(t)
	tk := task("import", "tenant-foo", "vcenter", "replicated")
	provider := newObject(providerGVK)
	provider.SetNamespace("tenant-foo")
	provider.SetName(sourceProviderName("vcenter"))
	provider.SetUID("provider-uid")
	vm := newObject(virtualMachineGVK)
	vm.SetNamespace("tenant-foo")
	vm.SetName("web")
	claims := []string{"copy-b", "copy-a"}

	c := clientfake.NewClientBuilder().WithScheme(s).WithObjects(
		provider, vm,
		copiedClaim("copy-a", "[ds] web/web.vmdk"),
		copiedClaim("copy-b", "[ds] web/web_1.vmdk"),
	).Build()
	r := &VMImportTaskReconciler{Client: c, Scheme: s, Inventory: &inventoryClient{
		BaseURL: inventory.URL, TokenFile: token, http: inventory.Client(),
	}}
	req := &migrationv1alpha1.VMImportRequest{ID: "vm-1", Disks: []migrationv1alpha1.VMImportDisk{
		{ID: "2000", Name: "system"}, {ID: "2001", Name: "data"},
	}}
	want := []string{"data", "system"}

	names, err := r.diskNames(context.Background(), tk, req, vm, "web", claims)
	if err != nil || !slices.Equal(names, want) {
		t.Fatalf("names = %v, err = %v, want %v", names, err, want)
	}

	// A resumed pass: the handoff has already replaced a claim.
	if err := c.Delete(context.Background(), copiedClaim("copy-b", "")); err != nil {
		t.Fatal(err)
	}
	stored := &unstructured.Unstructured{}
	stored.SetGroupVersionKind(virtualMachineGVK)
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "tenant-foo", Name: "web"}, stored); err != nil {
		t.Fatal(err)
	}
	names, err = r.diskNames(context.Background(), tk, req, stored, "web", claims)
	if err != nil || !slices.Equal(names, want) {
		t.Fatalf("resumed names = %v, err = %v, want %v", names, err, want)
	}
}

func TestDiskNamesDefaultToTheInstanceName(t *testing.T) {
	names, err := (&VMImportTaskReconciler{}).diskNames(context.Background(), nil,
		&migrationv1alpha1.VMImportRequest{ID: "vm-1"}, nil, "web", []string{"a", "b"})
	if err != nil || !slices.Equal(names, []string{"web-disk-0", "web-disk-1"}) {
		t.Fatalf("names = %v, err = %v", names, err)
	}
}
