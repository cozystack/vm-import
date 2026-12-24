// SPDX-License-Identifier: Apache-2.0

package migrationcontroller

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	migrationv1alpha1 "github.com/cozystack/vm-import/api/migration/v1alpha1"
)

// The VM picker in the console needs to offer machine names while writing
// managed-object references, and only Forklift's inventory knows the mapping.
// The aggregated API that serves dropdowns lists Kubernetes objects with a
// dynamic client and has no way to speak HTTPS to the inventory, nor should it
// grow one: that would put the source's credentials path in a second component.
// So this controller — which already holds an inventory client — publishes the
// list, and the option provider reads it back as an ordinary object.
//
// The list lives in its own ConfigMap rather than on the Source's status. A
// status carrying thousands of entries is rewritten on every refresh and wakes
// everything watching the Source; a separate object is read only by the thing
// that needs it, and an ownerReference still has it deleted with the Source.
// maxPublishedBytes bounds the list. etcd refuses objects over 1.5 MiB and the
// API server refuses ConfigMaps over 1 MiB, so the list is cut before that.
const maxPublishedBytes = 900 << 10

// encodeInventory renders the list as a JSON array of at most limit bytes and
// reports whether VMs were left out. Templates are skipped: they cannot be
// imported.
func encodeInventory(vms []inventoryVM, limit int) (encoded []byte, truncated bool, err error) {
	encoded = []byte("[")
	for i := range vms {
		if vms[i].IsTemplate {
			continue
		}
		entry, err := json.Marshal(publishedVM(&vms[i]))
		if err != nil {
			return nil, false, err
		}
		if len(encoded)+len(entry)+2 > limit {
			truncated = true
			break
		}
		if len(encoded) > 1 {
			encoded = append(encoded, ',')
		}
		encoded = append(encoded, entry...)
	}
	return append(encoded, ']'), truncated, nil
}

func publishedVM(vm *inventoryVM) migrationv1alpha1.PublishedVM {
	out := migrationv1alpha1.PublishedVM{
		ID:             vm.ID,
		Name:           vm.Name,
		Path:           vm.Path,
		PowerState:     vm.PowerState,
		Firmware:       vm.Firmware,
		SecureBoot:     vm.SecureBoot,
		Guest:          vm.GuestName,
		CPUs:           vm.CPUCount,
		MemoryMiB:      vm.MemoryMB,
		ChangeTracking: vm.ChangeTrackingEnabled,
		Snapshot:       vm.Snapshot.ID != "",
	}
	if len(vm.NICs) > 0 {
		out.MACAddress = usableMAC(vm.NICs[0].MAC)
	}
	for _, disk := range vm.Disks {
		out.Disks = append(out.Disks, migrationv1alpha1.PublishedDisk{
			ID:            strconv.Itoa(int(disk.Key)),
			File:          disk.File,
			CapacityBytes: disk.Capacity,
			Shared:        disk.Shared,
			RDM:           disk.RDM,
		})
	}
	return out
}

// publishInventory refreshes the source's VM list. A failure here never fails
// the Source: the connection is what the Source reports on, and an inventory
// that is briefly unavailable should degrade the picker, not the status.
func (r *VMImportSourceReconciler) publishInventory(ctx context.Context, src *migrationv1alpha1.VMImportSource) error {
	if r.Inventory == nil {
		return nil
	}

	provider := newObject(providerGVK)
	if err := r.Get(ctx, types.NamespacedName{
		Namespace: src.Namespace, Name: sourceProviderName(src.Name),
	}, provider); err != nil {
		return err
	}
	uid := string(provider.GetUID())
	if uid == "" {
		return fmt.Errorf("source Provider %s/%s has no UID yet", src.Namespace, sourceProviderName(src.Name))
	}

	vms, err := r.Inventory.VMs(ctx, uid)
	if err != nil {
		return err
	}

	// Sorted by name so the dropdown is stable across refreshes and the
	// truncation, when it happens, is at least predictable.
	sort.Slice(vms, func(i, j int) bool { return vms[i].Name < vms[j].Name })
	encoded, truncated, err := encodeInventory(vms, maxPublishedBytes)
	if err != nil {
		return err
	}

	cm := &corev1.ConfigMap{}
	cm.Name = migrationv1alpha1.InventoryConfigMapName(src.Name)
	cm.Namespace = src.Namespace
	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, cm, func() error {
		if cm.Annotations == nil {
			cm.Annotations = map[string]string{}
		}
		if truncated {
			cm.Annotations[migrationv1alpha1.InventoryTruncatedAnnotation] = "true"
		} else {
			delete(cm.Annotations, migrationv1alpha1.InventoryTruncatedAnnotation)
		}
		cm.Data = map[string]string{migrationv1alpha1.InventoryVMsKey: string(encoded)}
		return controllerutil.SetControllerReference(src, cm, r.Scheme)
	})
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}
	return nil
}
