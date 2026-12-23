// SPDX-License-Identifier: Apache-2.0

package migrationcontroller

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	migrationv1alpha1 "github.com/cozystack/vm-import/api/migration/v1alpha1"
)

func taskWith(mode migrationv1alpha1.VMImportMode, cutover *metav1.Time) *migrationv1alpha1.VMImportTask {
	return &migrationv1alpha1.VMImportTask{
		Spec: migrationv1alpha1.VMImportTaskSpec{Mode: mode, CutoverAt: cutover},
	}
}

func TestCutover(t *testing.T) {
	now := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	past := &metav1.Time{Time: now.Add(-time.Hour)}
	future := &metav1.Time{Time: now.Add(time.Hour)}
	cold, warm := migrationv1alpha1.VMImportModeCold, migrationv1alpha1.VMImportModeWarm

	for name, tc := range map[string]struct {
		task     *migrationv1alpha1.VMImportTask
		syncedAt *metav1.Time
		delay    time.Duration
		cutover  string
		awaiting bool
	}{
		"mode unset":              {task: taskWith("", nil)},
		"cold now":                {task: taskWith(cold, nil)},
		"cold, time passed":       {task: taskWith(cold, past)},
		"cold, scheduled":         {task: taskWith(cold, future), delay: time.Hour},
		"warm, first copy":        {task: taskWith(warm, nil)},
		"warm, open-ended":        {task: taskWith(warm, nil), syncedAt: past, awaiting: true},
		"warm, scheduled":         {task: taskWith(warm, future), syncedAt: past, cutover: "2027-01-10T13:00:00Z", awaiting: true},
		"warm, cutover has begun": {task: taskWith(warm, past), syncedAt: past, cutover: "2027-01-10T11:00:00Z"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := coldStartDelay(tc.task, now); got != tc.delay {
				t.Errorf("coldStartDelay = %v, want %v", got, tc.delay)
			}
			if got := cutoverValue(tc.task); got != tc.cutover {
				t.Errorf("cutoverValue = %q, want %q", got, tc.cutover)
			}
			if got := awaitingCutover(tc.task, tc.syncedAt, now); got != tc.awaiting {
				t.Errorf("awaitingCutover = %v, want %v", got, tc.awaiting)
			}
		})
	}
}

func TestLastPrecopyIgnoresTheRunningOne(t *testing.T) {
	migration := &unstructured.Unstructured{Object: map[string]any{"status": map[string]any{"vms": []any{
		map[string]any{"warm": map[string]any{"precopies": []any{
			map[string]any{"start": "2027-01-10T10:00:00Z", "end": "2027-01-10T10:30:00Z"},
			map[string]any{"start": "2027-01-10T11:00:00Z", "end": "2027-01-10T11:05:00Z"},
			map[string]any{"start": "2027-01-10T12:00:00Z"},
		}}},
	}}}}
	got := lastPrecopy(migration)
	if got == nil || got.UTC().Format(time.RFC3339) != "2027-01-10T11:05:00Z" {
		t.Fatalf("lastPrecopy = %v", got)
	}
	if got := lastPrecopy(&unstructured.Unstructured{Object: map[string]any{}}); got != nil {
		t.Fatalf("lastPrecopy without a status = %v, want nil", got)
	}
}

func TestCheckDiskNames(t *testing.T) {
	source := &inventoryVM{Disks: []inventoryDisk{{Key: 2000}, {Key: 2001}}}
	for name, tc := range map[string]struct {
		disks []migrationv1alpha1.VMImportDisk
		want  string
	}{
		"none":      {},
		"all":       {disks: []migrationv1alpha1.VMImportDisk{{ID: "2001", Name: "b"}, {ID: "2000", Name: "a"}}},
		"partial":   {disks: []migrationv1alpha1.VMImportDisk{{ID: "2000", Name: "a"}}, want: "not listed"},
		"unknown":   {disks: []migrationv1alpha1.VMImportDisk{{ID: "2000", Name: "a"}, {ID: "2001", Name: "b"}, {ID: "9", Name: "c"}}, want: "has no disk 9"},
		"same name": {disks: []migrationv1alpha1.VMImportDisk{{ID: "2000", Name: "a"}, {ID: "2001", Name: "a"}}, want: "are named"},
	} {
		t.Run(name, func(t *testing.T) {
			got := checkDiskNames(&migrationv1alpha1.VMImportRequest{ID: "vm-1", Disks: tc.disks}, source)
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBaseBackingFile(t *testing.T) {
	for in, want := range map[string]string{
		"[ds] web/web.vmdk":          "[ds] web/web.vmdk",
		"[ds] web/web-000002.vmdk":   "[ds] web/web.vmdk",
		"[ds] web/web_1-000001.vmdk": "[ds] web/web_1.vmdk",
	} {
		if got := baseBackingFile(in); got != want {
			t.Errorf("baseBackingFile(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEncodeInventory(t *testing.T) {
	vms := []inventoryVM{
		{ID: "vm-1", Name: "web", CPUCount: 4, MemoryMB: 8192, Snapshot: inventoryRef{ID: "snapshot-1"},
			Disks: []inventoryDisk{{Key: 2000, Capacity: 10 << 30}}},
		{ID: "vm-2", Name: "golden", IsTemplate: true},
		{ID: "vm-3", Name: "db"},
	}
	encoded, truncated, err := encodeInventory(vms, 1<<20)
	if err != nil || truncated {
		t.Fatalf("truncated = %v, err = %v", truncated, err)
	}
	var got []migrationv1alpha1.PublishedVM
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Disks[0].ID != "2000" || got[0].Disks[0].CapacityBytes != 10<<30 || !got[0].Snapshot || got[1].ID != "vm-3" {
		t.Fatalf("published %+v", got)
	}

	limit := len(encoded) - 1
	encoded, truncated, err = encodeInventory(vms, limit)
	if err != nil || !truncated || len(encoded) > limit {
		t.Fatalf("limit %d: %d bytes, truncated = %v, err = %v", limit, len(encoded), truncated, err)
	}
	if err := json.Unmarshal(encoded, &got); err != nil || len(got) != 1 {
		t.Fatalf("cut list has %d VMs, err = %v", len(got), err)
	}
}

func TestPlanCriticalConditionIgnoresMapsStillSettling(t *testing.T) {
	condition := func(name string) any {
		return map[string]any{"type": name, "status": "True", "category": "Critical", "message": "m"}
	}
	plan := func(conditions ...any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{"status": map[string]any{"conditions": conditions}}}
	}
	if got := planCriticalCondition(plan(condition("NetworkMapNotReady"), condition("StorageMapNotReady"))); got != "" {
		t.Errorf("maps still settling fail the plan: %q", got)
	}
	if got := planCriticalCondition(plan(condition("StorageMapNotReady"), condition("VDDKInvalid"))); got != "VDDKInvalid: m" {
		t.Errorf("critical = %q", got)
	}
}
