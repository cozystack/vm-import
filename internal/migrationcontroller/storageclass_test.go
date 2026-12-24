// SPDX-License-Identifier: Apache-2.0

package migrationcontroller

import (
	"testing"

	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	migrationv1alpha1 "github.com/cozystack/vm-import/api/migration/v1alpha1"
)

// Cozystack's default class binds on first consumer, so an import that names
// no class must not end up there.
func TestResolveStorageClass(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := storagev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	immediate, wait := storagev1.VolumeBindingImmediate, storagev1.VolumeBindingWaitForFirstConsumer
	class := func(name string, mode *storagev1.VolumeBindingMode, isDefault string) *storagev1.StorageClass {
		return &storagev1.StorageClass{
			ObjectMeta: metav1.ObjectMeta{
				Name: name, Annotations: map[string]string{defaultStorageClassAnnotation: isDefault},
			},
			VolumeBindingMode: mode,
		}
	}

	for name, tc := range map[string]struct {
		task, controller, want string
	}{
		"the task's own class":            {task: "fast", controller: "replicated", want: "fast"},
		"the default for imports":         {controller: "replicated", want: "replicated"},
		"the cluster default is refused":  {},
		"a missing import default is too": {controller: "gone"},
	} {
		t.Run(name, func(t *testing.T) {
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
				class("local", &wait, "true"), class("replicated", &immediate, ""), class("fast", &immediate, ""),
			).Build()
			r := &VMImportTaskReconciler{Client: c, StorageClass: tc.controller}
			task := &migrationv1alpha1.VMImportTask{}
			task.Spec.StorageClass = tc.task

			got, err := r.resolveStorageClass(t.Context(), task)
			if got != tc.want || (err == nil) != (tc.want != "") {
				t.Errorf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}
