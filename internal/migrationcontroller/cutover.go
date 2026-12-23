// SPDX-License-Identifier: Apache-2.0

package migrationcontroller

import (
	"context"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	migrationv1alpha1 "github.com/cozystack/vm-import/api/migration/v1alpha1"
)

const forkliftTypeWarm = "warm"

func isWarm(task *migrationv1alpha1.VMImportTask) bool {
	return task.Spec.Mode == migrationv1alpha1.VMImportModeWarm
}

// coldStartDelay is how long a cold import still has to wait. Forklift powers
// the source VM off as its first step, so for a cold import the cutover is the
// moment the Migration is created.
func coldStartDelay(task *migrationv1alpha1.VMImportTask, now time.Time) time.Duration {
	if isWarm(task) || task.Spec.CutoverAt == nil {
		return 0
	}
	return max(task.Spec.CutoverAt.Sub(now), 0)
}

// cutoverValue is the Migration's spec.cutover, empty for a cold import.
func cutoverValue(task *migrationv1alpha1.VMImportTask) string {
	if !isWarm(task) || task.Spec.CutoverAt == nil {
		return ""
	}
	return task.Spec.CutoverAt.UTC().Format(time.RFC3339)
}

// syncCutover carries a changed spec.cutoverAt to a running warm Migration.
// Forklift ignores the field once the cutover has begun.
func (r *VMImportTaskReconciler) syncCutover(
	ctx context.Context,
	task *migrationv1alpha1.VMImportTask,
	migration *unstructured.Unstructured,
) error {
	if !isWarm(task) {
		return nil
	}
	want := cutoverValue(task)
	have, _, _ := unstructured.NestedString(migration.Object, "spec", "cutover")
	if want == have {
		return nil
	}
	before := migration.DeepCopy()
	if want == "" {
		unstructured.RemoveNestedField(migration.Object, "spec", "cutover")
	} else if err := unstructured.SetNestedField(migration.Object, want, "spec", "cutover"); err != nil {
		return err
	}
	return r.Patch(ctx, migration, client.MergeFrom(before))
}

// lastPrecopy returns when the newest finished copy of a warm Migration ended,
// or nil while the first one still runs.
func lastPrecopy(migration *unstructured.Unstructured) *metav1.Time {
	vms, _, _ := unstructured.NestedSlice(migration.Object, "status", "vms")
	var last *metav1.Time
	for _, raw := range vms {
		vm, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		precopies, _, _ := unstructured.NestedSlice(vm, "warm", "precopies")
		for _, rawCopy := range precopies {
			precopy, ok := rawCopy.(map[string]any)
			if !ok {
				continue
			}
			end, _, _ := unstructured.NestedString(precopy, "end")
			parsed, err := time.Parse(time.RFC3339, end)
			if err != nil || (last != nil && !parsed.After(last.Time)) {
				continue
			}
			last = &metav1.Time{Time: parsed}
		}
	}
	return last
}

// awaitingCutover reports whether a warm import has nothing to do but keep
// copying changes: a copy is complete and the cutover has not come.
func awaitingCutover(task *migrationv1alpha1.VMImportTask, syncedAt *metav1.Time, now time.Time) bool {
	return isWarm(task) && syncedAt != nil &&
		(task.Spec.CutoverAt == nil || task.Spec.CutoverAt.After(now))
}
