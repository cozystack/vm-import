// SPDX-License-Identifier: Apache-2.0

package migrationcontroller

import (
	"context"
	"encoding/json"
	"testing"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	migrationv1alpha1 "github.com/cozystack/vm-import/api/migration/v1alpha1"
)

// A task may be created with `networks: []`, which this controller's types
// cannot tell from no networks. Writing the spec back would drop the list and
// be refused, since vms is immutable, and the import would never start.
func TestClaimingATaskWritesItsFinalizersOnly(t *testing.T) {
	src := readySource("vcenter", "tenant-foo")
	tk := task("import", "tenant-foo", "vcenter", "replicated", migrationv1alpha1.VMImportRequest{ID: "vm-1", Name: "web-01"})
	tk.Finalizers = nil

	var patches [][]byte
	c := clientfake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(src, tk).WithStatusSubresource(src, tk).
		WithInterceptorFuncs(interceptor.Funcs{
			Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				if _, ok := obj.(*migrationv1alpha1.VMImportTask); ok {
					t.Error("the whole task is written back")
				}
				return c.Update(ctx, obj, opts...)
			},
			Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				if _, ok := obj.(*migrationv1alpha1.VMImportTask); ok {
					data, err := patch.Data(obj)
					if err != nil {
						t.Fatal(err)
					}
					patches = append(patches, data)
				}
				return c.Patch(ctx, obj, patch, opts...)
			},
		}).Build()

	r := &VMImportTaskReconciler{Client: c, Scheme: testScheme(t), Recorder: record.NewFakeRecorder(10)}
	// What follows the claim needs a storage class and does not matter here.
	_, _ = r.Reconcile(t.Context(), reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "tenant-foo", Name: "import"}})

	if len(patches) != 1 {
		t.Fatalf("the task was patched %d times, want once", len(patches))
	}
	var body map[string]any
	if err := json.Unmarshal(patches[0], &body); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["metadata"]; !ok || len(body) != 1 {
		t.Errorf("patch = %s, want metadata only", patches[0])
	}

	got := &migrationv1alpha1.VMImportTask{}
	if err := c.Get(t.Context(), client.ObjectKeyFromObject(tk), got); err != nil {
		t.Fatal(err)
	}
	if len(got.Finalizers) != 1 || got.Finalizers[0] != migrationv1alpha1.TaskFinalizer {
		t.Errorf("finalizers = %v", got.Finalizers)
	}
}
