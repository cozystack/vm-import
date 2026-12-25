// SPDX-License-Identifier: Apache-2.0

package migrationcontroller

import (
	"context"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

// patchFinalizers writes the finalizers that change sets, and nothing else.
// An update would write the whole object the way this controller's types read
// it, where an empty list and a missing one are the same: the apiserver sees
// a changed field and refuses it where the field is immutable.
func patchFinalizers(ctx context.Context, c client.Client, obj client.Object, change func()) error {
	before, ok := obj.DeepCopyObject().(client.Object)
	if !ok {
		return fmt.Errorf("%T is not a client object", obj)
	}
	change()
	return c.Patch(ctx, obj, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
}
