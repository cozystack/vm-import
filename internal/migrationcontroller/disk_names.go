// SPDX-License-Identifier: Apache-2.0

package migrationcontroller

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	migrationv1alpha1 "github.com/cozystack/vm-import/api/migration/v1alpha1"
)

const (
	// diskSourceAnnotation is where Forklift records the backing file a claim
	// was copied from. It is the only link between a claim and a source disk:
	// Forklift orders the VM's volumes its own way, not as the inventory does.
	diskSourceAnnotation = "forklift.konveyor.io/disk-source"

	// diskNamesAnnotation holds, on the VM Forklift built, the VMDisk name of
	// each of its claims. The handoff deletes the claims one by one, and a pass
	// that resumes after that could no longer read their disk-source.
	diskNamesAnnotation = "forklift.cozystack.io/disk-names"
)

// snapshotSuffix is what a snapshot adds to a disk's backing file.
var snapshotSuffix = regexp.MustCompile(`-\d{6}\.vmdk$`)

func baseBackingFile(file string) string {
	return snapshotSuffix.ReplaceAllString(file, ".vmdk")
}

// checkDiskNames verifies that the request names exactly the disks the source
// VM has, none of them larger than the request expects. It returns what is wrong, or "".
func checkDiskNames(req *migrationv1alpha1.VMImportRequest, vm *inventoryVM) string {
	if len(req.Disks) == 0 {
		return ""
	}
	requested := map[string]bool{}
	sizes := map[string]*resource.Quantity{}
	names := map[string]bool{}
	for _, disk := range req.Disks {
		requested[disk.ID] = true
		sizes[disk.ID] = disk.Size
		if names[disk.Name] {
			return fmt.Sprintf("two disks of VM %s are named %q", req.ID, disk.Name)
		}
		names[disk.Name] = true
	}
	for _, disk := range vm.Disks {
		id := strconv.Itoa(int(disk.Key))
		if !requested[id] {
			return fmt.Sprintf("disk %s (%s) of VM %s is not listed in spec.vms[].disks", id, disk.File, req.ID)
		}
		if size := sizes[id]; size != nil && size.CmpInt64(disk.Capacity) < 0 {
			return fmt.Sprintf("disk %s of VM %s is %s now, larger than the %s expected", id, req.ID,
				resource.NewQuantity(disk.Capacity, resource.BinarySI), size)
		}
		delete(requested, id)
	}
	for _, disk := range req.Disks {
		if requested[disk.ID] {
			return fmt.Sprintf("VM %s has no disk %s", req.ID, disk.ID)
		}
	}
	return ""
}

// diskNames returns the VMDisk name of every claim, in the claims' order.
func (r *VMImportTaskReconciler) diskNames(
	ctx context.Context,
	task *migrationv1alpha1.VMImportTask,
	req *migrationv1alpha1.VMImportRequest,
	vm *unstructured.Unstructured,
	name string,
	claims []string,
) ([]string, error) {
	if len(req.Disks) == 0 {
		names := make([]string, len(claims))
		for i := range claims {
			names[i] = fmt.Sprintf("%s-disk-%d", name, i)
		}
		return names, nil
	}

	if recorded, ok := vm.GetAnnotations()[diskNamesAnnotation]; ok {
		var names []string
		if err := json.Unmarshal([]byte(recorded), &names); err != nil {
			return nil, fmt.Errorf("reading %s of VirtualMachine %s: %w", diskNamesAnnotation, vm.GetName(), err)
		}
		if len(names) == len(claims) {
			return names, nil
		}
	}

	source, err := r.inventoryVM(ctx, task, req.ID)
	if err != nil {
		return nil, err
	}
	idByFile := map[string]string{}
	for _, disk := range source.Disks {
		idByFile[baseBackingFile(disk.File)] = strconv.Itoa(int(disk.Key))
	}
	names := make([]string, len(claims))
	for i, claimName := range claims {
		claim := &corev1.PersistentVolumeClaim{}
		if err := r.Get(ctx, types.NamespacedName{Namespace: task.Namespace, Name: claimName}, claim); err != nil {
			return nil, err
		}
		file := baseBackingFile(claim.Annotations[diskSourceAnnotation])
		id := idByFile[file]
		at := slices.IndexFunc(req.Disks, func(d migrationv1alpha1.VMImportDisk) bool { return d.ID == id })
		if id == "" || at < 0 {
			return nil, &validationError{
				reason:  migrationv1alpha1.ReasonDiskMismatch,
				message: fmt.Sprintf("the copied volume %s comes from %q, which matches no disk in spec.vms[].disks", claimName, file),
			}
		}
		names[i] = req.Disks[at].Name
	}

	encoded, err := json.Marshal(names)
	if err != nil {
		return nil, err
	}
	before := vm.DeepCopy()
	annotations := vm.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[diskNamesAnnotation] = string(encoded)
	vm.SetAnnotations(annotations)
	return names, r.Patch(ctx, vm, client.MergeFrom(before))
}
