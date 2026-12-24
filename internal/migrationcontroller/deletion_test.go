// SPDX-License-Identifier: Apache-2.0

package migrationcontroller

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	migrationv1alpha1 "github.com/cozystack/vm-import/api/migration/v1alpha1"
)

// Deleting a source mid-transfer took the Provider and the credentials away
// from a Migration that had already powered the source VM off.
func TestDeletedSourceWaitsForStartedImports(t *testing.T) {
	now := metav1.Now()
	for name, tc := range map[string]struct {
		phase   migrationv1alpha1.VMImportTaskPhase
		started bool
		source  string
		held    bool
	}{
		"copying":        {migrationv1alpha1.VMImportTaskPhaseTransferring, true, "vcenter", true},
		"syncing":        {migrationv1alpha1.VMImportTaskPhaseSyncing, true, "vcenter", true},
		"finished":       {migrationv1alpha1.VMImportTaskPhaseSucceeded, true, "vcenter", false},
		"not started":    {migrationv1alpha1.VMImportTaskPhasePending, false, "vcenter", false},
		"another source": {migrationv1alpha1.VMImportTaskPhaseTransferring, true, "other", false},
	} {
		t.Run(name, func(t *testing.T) {
			s := testScheme(t)
			src := readySource("vcenter", settleNS)
			src.Finalizers = []string{migrationv1alpha1.SourceFinalizer}
			src.DeletionTimestamp = &now
			tk := task("import", settleNS, tc.source, "replicated")
			tk.Status.Phase = tc.phase
			if tc.started {
				tk.Status.StartedAt = &now
			}
			c := clientfake.NewClientBuilder().WithScheme(s).WithObjects(src, tk).
				WithStatusSubresource(&migrationv1alpha1.VMImportSource{}).Build()
			r := &VMImportSourceReconciler{Client: c, Scheme: s}
			key := client.ObjectKeyFromObject(src)
			if _, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: key}); err != nil {
				t.Fatalf("reconcile: %v", err)
			}

			got := &migrationv1alpha1.VMImportSource{}
			err := c.Get(context.Background(), key, got)
			if !tc.held {
				if !apierrors.IsNotFound(err) {
					t.Fatalf("the source is still there, get returned %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("the source went away under a running import: %v", err)
			}
			ready := meta.FindStatusCondition(got.Status.Conditions, migrationv1alpha1.SourceReadyCondition)
			if ready == nil || ready.Reason != migrationv1alpha1.ReasonDeletionBlocked {
				t.Errorf("Ready = %+v, want reason %s", ready, migrationv1alpha1.ReasonDeletionBlocked)
			}
		})
	}
}

// A started import whose source is gone can never finish, so it has to say so
// instead of staying Pending.
func TestTaskFailsWhenItsSourceIsGone(t *testing.T) {
	for name, tc := range map[string]struct {
		started bool
		want    migrationv1alpha1.VMImportTaskPhase
	}{
		"started":     {true, migrationv1alpha1.VMImportTaskPhaseFailed},
		"not started": {false, migrationv1alpha1.VMImportTaskPhasePending},
	} {
		t.Run(name, func(t *testing.T) {
			s := testScheme(t)
			tk := task("import", settleNS, "vcenter", "replicated",
				migrationv1alpha1.VMImportRequest{ID: "vm-1", Name: "web-01"})
			if tc.started {
				now := metav1.Now()
				tk.Status.StartedAt = &now
			}
			c := clientfake.NewClientBuilder().WithScheme(s).WithObjects(tk).
				WithStatusSubresource(&migrationv1alpha1.VMImportTask{}).Build()
			r := &VMImportTaskReconciler{Client: c, Scheme: s, Recorder: record.NewFakeRecorder(10)}
			key := client.ObjectKeyFromObject(tk)
			if _, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: key}); err != nil {
				t.Fatalf("reconcile: %v", err)
			}
			got := &migrationv1alpha1.VMImportTask{}
			if err := c.Get(context.Background(), key, got); err != nil {
				t.Fatal(err)
			}
			if got.Status.Phase != tc.want {
				t.Errorf("phase = %q, want %q", got.Status.Phase, tc.want)
			}
		})
	}
}

func TestCheckDiskNamesRefusesAGrownDisk(t *testing.T) {
	const gib = int64(1) << 30
	size := resource.MustParse("3Gi")
	req := &migrationv1alpha1.VMImportRequest{ID: "vm-1", Disks: []migrationv1alpha1.VMImportDisk{
		{ID: "2000", Name: "root", Size: &size},
	}}
	if why := checkDiskNames(req, &inventoryVM{Disks: []inventoryDisk{{Key: 2000, Capacity: 3 * gib}}}); why != "" {
		t.Errorf("a disk of the expected size is refused: %s", why)
	}
	why := checkDiskNames(req, &inventoryVM{Disks: []inventoryDisk{{Key: 2000, Capacity: 5 * gib}}})
	if !strings.Contains(why, "5Gi") {
		t.Errorf("a disk grown to 5Gi gives %q", why)
	}
}

// A task deleted during the handoff left its volume on Retain: nothing the
// tenant could delete afterwards ever freed it.
func TestDeletedTaskGivesUpItsHandoff(t *testing.T) {
	for name, withDisk := range map[string]bool{"with a VMDisk": true, "without a VMDisk": false} {
		t.Run(name, func(t *testing.T) {
			s := testScheme(t)
			tk := task("import", settleNS, "vcenter", "replicated",
				migrationv1alpha1.VMImportRequest{ID: "vm-1", Name: "web-01"})
			now := metav1.Now()
			tk.DeletionTimestamp = &now
			tk.Finalizers = []string{migrationv1alpha1.TaskFinalizer}
			policy := corev1.PersistentVolumeReclaimDelete
			pv, claim, dv, disk := settledHandoff(tk)
			objs := []client.Object{tk, pv, claim, dv, classWithPolicy("replicated", &policy)}
			if withDisk {
				objs = append(objs, disk)
			}
			c := clientfake.NewClientBuilder().WithScheme(s).WithObjects(objs...).Build()
			r := &VMImportTaskReconciler{Client: c, Scheme: s, Recorder: record.NewFakeRecorder(10)}
			if _, err := r.finalize(context.Background(), tk); err != nil {
				t.Fatalf("finalize: %v", err)
			}

			if got := reclaimPolicyOf(t, c); got != policy {
				t.Errorf("reclaim policy = %s, want %s", got, policy)
			}
			err := c.Get(context.Background(), types.NamespacedName{Namespace: settleNS, Name: settleTarget},
				&corev1.PersistentVolumeClaim{})
			if withDisk && err != nil {
				t.Errorf("the claim of an imported VMDisk is gone: %v", err)
			}
			if !withDisk && !apierrors.IsNotFound(err) {
				t.Errorf("a claim without a VMDisk stays, get returned %v", err)
			}
		})
	}
}
