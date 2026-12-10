package sync

import "testing"

func SetPushRefBatch(t *testing.T, n int) {
	saved := pushRefBatch
	pushRefBatch = n
	t.Cleanup(func() { pushRefBatch = saved })
}
