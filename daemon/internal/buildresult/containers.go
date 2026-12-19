package buildresult

import (
	"context"
	"strconv"
	"strings"

	"github.com/containerd/containerd/v2/core/content"
	"github.com/containerd/containerd/v2/core/leases"
	cerrdefs "github.com/containerd/errdefs"
	"github.com/opencontainers/go-digest"
)

// ContainerSnapshots returns the snapshots of the build results that
// containers were created from, each once.
func ContainerSnapshots(ctx context.Context, lm leases.Manager, cs content.InfoProvider, snapshotter string) ([]string, error) {
	ls, err := lm.List(ctx, "labels."+strconv.Quote(LeaseLabel))
	if err != nil {
		return nil, err
	}
	seen := map[digest.Digest]struct{}{}
	var snapshots []string
	for _, l := range ls {
		if strings.HasPrefix(l.ID, ExporterLeasePrefix) {
			continue
		}
		dgst, err := digest.Parse(l.Labels[LeaseLabel])
		if err != nil {
			continue
		}
		if _, ok := seen[dgst]; ok {
			continue
		}
		seen[dgst] = struct{}{}
		info, err := cs.Info(ctx, dgst)
		if err != nil {
			// The record is gone if its last container was removed after
			// the leases were listed.
			if cerrdefs.IsNotFound(err) {
				continue
			}
			return nil, err
		}
		if sn := info.Labels[SnapshotLabel(snapshotter)]; sn != "" {
			snapshots = append(snapshots, sn)
		}
	}
	return snapshots, nil
}
