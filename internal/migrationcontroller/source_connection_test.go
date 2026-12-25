package migrationcontroller

import (
	"net/http"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	migrationv1alpha1 "github.com/cozystack/vm-import/api/migration/v1alpha1"
)

// Forklift tests the connection to a source all the time, and a source that
// misses one test is back at the next. Failed is final, so such a moment must
// not end an import, least of all a warm one that has been copying for days.
func TestALostSourceConnectionDoesNotFailAnImport(t *testing.T) {
	const vmID = "vm-1"

	cases := map[string]struct {
		before    migrationv1alpha1.VMImportTaskPhase
		inventory int
		want      migrationv1alpha1.VMImportTaskPhase
	}{
		"not started": {"", http.StatusOK, migrationv1alpha1.VMImportTaskPhaseValidating},
		"copying":     {migrationv1alpha1.VMImportTaskPhaseTransferring, http.StatusOK, migrationv1alpha1.VMImportTaskPhaseTransferring},
		// The inventory is empty while it is loaded again.
		"copying, the inventory is reloaded": {
			migrationv1alpha1.VMImportTaskPhaseTransferring, http.StatusNotFound, migrationv1alpha1.VMImportTaskPhaseTransferring,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, caSecret, tokenFile := inventoryHarness(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.inventory)
				_, _ = w.Write([]byte(`{"id":"vm-1","name":"web-01"}`))
			})

			tk := task("import", "tenant-foo", "vcenter", "replicated",
				migrationv1alpha1.VMImportRequest{ID: vmID, Name: "web-01"})
			tk.Status.VMs = []migrationv1alpha1.VMImportStatus{{ID: vmID, Name: "web-01", Phase: tc.before}}
			src := readySource("vcenter", "tenant-foo")

			provider := newObject(providerGVK)
			provider.SetName(sourceProviderName("vcenter"))
			provider.SetNamespace("tenant-foo")
			provider.SetUID(types.UID("provider-uid"))

			plan := newObject(planGVK)
			plan.SetName(planName("import", vmID))
			plan.SetNamespace("tenant-foo")
			if err := unstructured.SetNestedSlice(plan.Object, []any{map[string]any{
				"type": "SourceProviderNotReady", "status": "True", "category": "Critical", "message": "m",
			}}, "status", "conditions"); err != nil {
				t.Fatal(err)
			}

			objects := clientfake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(tk, src, provider, plan, caSecret)
			if tc.before != "" {
				migration := newObject(migrationGVK)
				migration.SetName(plan.GetName())
				migration.SetNamespace("tenant-foo")
				objects = objects.WithObjects(migration)
			}
			c := objects.Build()
			r := &VMImportTaskReconciler{
				Client: c, Scheme: testScheme(t), Recorder: record.NewFakeRecorder(10),
				Inventory: &inventoryClient{BaseURL: srv.URL, Namespace: "cozy-forklift", Reader: c, TokenFile: tokenFile},
			}

			got, again, err := r.reconcileVM(t.Context(), tk, src, &tk.Spec.VMs[0])
			if err != nil {
				t.Fatal(err)
			}
			if got.Phase != tc.want || !again {
				t.Errorf("phase = %q (%s), watched on = %v; want %q and watched on", got.Phase, got.Message, again, tc.want)
			}
		})
	}
}
