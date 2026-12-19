package buildkit

import (
	"context"

	"github.com/containerd/containerd/v2/core/content"
	"github.com/containerd/containerd/v2/core/leases"
	"github.com/moby/buildkit/cache"
	"github.com/moby/moby/v2/daemon/internal/buildresult"
	"github.com/opencontainers/go-digest"
)

// buildResultRefChecker reports the cache records whose snapshots are the
// filesystems of build results that containers were created from, so that
// BuildKit marks them shared and prune keeps them.
func buildResultRefChecker(lm leases.Manager, cs content.InfoProvider, snapshotter string) cache.ExternalRefCheckerFunc {
	return func() (cache.ExternalRefChecker, error) {
		ids, err := buildresult.ContainerSnapshots(context.TODO(), lm, cs, snapshotter)
		if err != nil {
			return nil, err
		}
		c := make(buildResultChecker, len(ids))
		for _, id := range ids {
			c[id] = struct{}{}
		}
		return c, nil
	}
}

type buildResultChecker map[string]struct{}

func (c buildResultChecker) Exists(_ string, _ []digest.Digest, snapshotID string) bool {
	_, ok := c[snapshotID]
	return ok
}
