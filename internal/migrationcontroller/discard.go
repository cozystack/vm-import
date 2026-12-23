// SPDX-License-Identifier: Apache-2.0

package migrationcontroller

import (
	"context"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	migrationv1alpha1 "github.com/cozystack/vm-import/api/migration/v1alpha1"
)

// discardHandoff cleans up after a task deleted between the end of a transfer
// and the end of its handoff. The handoff holds every volume on Retain while it
// is re-bound, so a task that goes away in that window would leave volumes no
// deletion ever reclaims.
//
// A volume that already has its VMDisk keeps it: the VMDisk is the tenant's to
// delete, and only gets its class's reclaim policy back. Everything short of a
// VMDisk is deleted, and so is the VirtualMachine the engine built.
func (r *VMImportTaskReconciler) discardHandoff(ctx context.Context, task *migrationv1alpha1.VMImportTask) error {
	for i := range task.Spec.VMs {
		req := &task.Spec.VMs[i]
		if prev := findVMStatus(task.Status.VMs, req.ID); prev != nil &&
			prev.Phase == migrationv1alpha1.VMImportTaskPhaseSucceeded {
			continue
		}

		claims := &corev1.PersistentVolumeClaimList{}
		if err := r.List(ctx, claims, client.InNamespace(task.Namespace),
			client.MatchingLabels(outputMarkers(task, req.ID))); err != nil {
			return err
		}
		for j := range claims.Items {
			if err := r.discardReplacement(ctx, task, req.ID, &claims.Items[j]); err != nil {
				return err
			}
		}

		vm, err := r.findForkliftVM(ctx, task, req)
		if err != nil {
			return err
		}
		if vm == nil {
			continue
		}
		// The handoff takes the VirtualMachine's owner reference off a claim
		// before it replaces it, so these are not all collected with it.
		for _, name := range forkliftVMClaims(vm) {
			claim := &corev1.PersistentVolumeClaim{}
			err := r.Get(ctx, types.NamespacedName{Namespace: task.Namespace, Name: name}, claim)
			if apierrors.IsNotFound(err) {
				continue
			}
			if err != nil {
				return err
			}
			if err := r.discardClaim(ctx, claim); err != nil {
				return err
			}
		}
		if err := r.Delete(ctx, vm); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}
	return nil
}

// discardReplacement settles or deletes one claim the handoff created.
func (r *VMImportTaskReconciler) discardReplacement(
	ctx context.Context,
	task *migrationv1alpha1.VMImportTask,
	vmID string,
	claim *corev1.PersistentVolumeClaim,
) error {
	disk := newObject(vmDiskGVK)
	err := r.Get(ctx, types.NamespacedName{
		Namespace: claim.Namespace, Name: strings.TrimPrefix(claim.Name, vmDiskReleasePrefix),
	}, disk)
	if err != nil && !apierrors.IsNotFound(err) && !meta.IsNoMatchError(err) {
		return err
	}
	if err == nil && isOwnOutput(disk, task, vmID) {
		return r.restoreReclaimPolicy(ctx, claim)
	}
	return r.discardClaim(ctx, claim)
}

// discardClaim deletes a claim, the DataVolume of its name and, through the
// reclaim policy, the volume behind it.
func (r *VMImportTaskReconciler) discardClaim(ctx context.Context, claim *corev1.PersistentVolumeClaim) error {
	if err := r.restoreReclaimPolicy(ctx, claim); err != nil {
		return err
	}
	dv := newObject(dataVolumeGVK)
	dv.SetNamespace(claim.Namespace)
	dv.SetName(claim.Name)
	if err := r.Delete(ctx, dv); err != nil && !apierrors.IsNotFound(err) && !meta.IsNoMatchError(err) {
		return err
	}
	if err := r.Delete(ctx, claim); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return nil
}

// restoreReclaimPolicy gives the volume a claim names its class's policy back.
func (r *VMImportTaskReconciler) restoreReclaimPolicy(ctx context.Context, claim *corev1.PersistentVolumeClaim) error {
	if claim.Spec.VolumeName == "" {
		return nil
	}
	pv := &corev1.PersistentVolume{}
	if err := r.Get(ctx, types.NamespacedName{Name: claim.Spec.VolumeName}, pv); err != nil {
		return client.IgnoreNotFound(err)
	}
	policy, err := r.classReclaimPolicy(ctx, pv.Spec.StorageClassName)
	if err != nil || pv.Spec.PersistentVolumeReclaimPolicy == policy {
		return err
	}
	pv.Spec.PersistentVolumeReclaimPolicy = policy
	return r.Update(ctx, pv)
}
