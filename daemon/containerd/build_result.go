package containerd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/containerd/containerd/v2/core/content"
	cerrdefs "github.com/containerd/errdefs"
	"github.com/containerd/log"
	"github.com/containerd/platforms"
	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
	"github.com/moby/moby/v2/daemon/internal/buildresult"
	"github.com/moby/moby/v2/daemon/internal/image"
	"github.com/moby/moby/v2/errdefs"
	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/identity"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// GetBuildResult returns the image config of a build result that the build
// that produced it, or a container created from it, still keeps alive.
func (i *ImageService) GetBuildResult(ctx context.Context, dgst digest.Digest, platform *ocispec.Platform) (*image.Image, error) {
	// Only a lease created by the exporter, or by a container created from a
	// build result, makes a digest a build result, so that an arbitrary blob
	// in the content store cannot be used as one.
	ls, err := i.client.LeasesService().List(ctx, "labels."+strconv.Quote(buildresult.LeaseLabel)+"=="+strconv.Quote(dgst.String()))
	if err != nil {
		return nil, err
	}
	if len(ls) == 0 {
		return nil, errdefs.NotFound(errors.New("build result not found"))
	}

	dt, err := content.ReadBlob(ctx, i.content, ocispec.Descriptor{Digest: dgst})
	if err != nil {
		if cerrdefs.IsNotFound(err) {
			return nil, errdefs.NotFound(errors.New("build result not found"))
		}
		return nil, err
	}
	config, _, err := buildresult.ParseRecord(dt)
	if err != nil {
		return nil, errdefs.System(err)
	}
	var ociImage dockerspec.DockerOCIImage
	if err := json.Unmarshal(config, &ociImage); err != nil {
		return nil, errdefs.System(fmt.Errorf("invalid build result config: %w", err))
	}

	if platform != nil && !platforms.OnlyStrict(*platform).Match(ociImage.Platform) {
		return nil, errdefs.InvalidParameter(fmt.Errorf("build result platform %s does not match the requested platform %s", platforms.FormatAll(ociImage.Platform), platforms.FormatAll(*platform)))
	}

	return dockerOciImageToDockerImagePartial(image.ID(dgst), ociImage), nil
}

// BuildResultDiskUsage returns the size of the snapshots of the build results
// that containers were created from, including their ancestors. Snapshots
// shared by several build results are counted once, and snapshots of images
// are left to the image disk usage.
func (i *ImageService) BuildResultDiskUsage(ctx context.Context) (int64, error) {
	snapshots, err := buildresult.ContainerSnapshots(ctx, i.client.LeasesService(), i.content, i.StorageDriver())
	if err != nil {
		return 0, err
	}
	if len(snapshots) == 0 {
		return 0, nil
	}
	sn := i.client.SnapshotService(i.StorageDriver())
	seen, err := i.imageSnapshots(ctx)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, next := range snapshots {
		for next != "" {
			if _, ok := seen[next]; ok {
				break
			}
			seen[next] = struct{}{}
			// The snapshot is gone if its last container was removed
			// after the snapshots were listed.
			info, err := sn.Stat(ctx, next)
			if err != nil {
				if cerrdefs.IsNotFound(err) {
					break
				}
				return 0, fmt.Errorf("failed to stat snapshot %s: %w", next, err)
			}
			usage, err := sn.Usage(ctx, next)
			if err != nil {
				if cerrdefs.IsNotFound(err) {
					break
				}
				return 0, fmt.Errorf("failed to get usage of snapshot %s: %w", next, err)
			}
			total += usage.Size
			next = info.Parent
		}
	}
	return total, nil
}

// imageSnapshots returns the snapshots of unpacked images, including their
// ancestors: the snapshots that ImageDiskUsage counts.
func (i *ImageService) imageSnapshots(ctx context.Context) (map[string]struct{}, error) {
	imgs, err := i.images.List(ctx)
	if err != nil {
		return nil, err
	}
	sn := i.client.SnapshotService(i.StorageDriver())
	snapshots := map[string]struct{}{}
	for _, img := range imgs {
		if err := i.walkImageManifests(ctx, img, func(platformImg *ImageManifest) error {
			if unpacked, err := platformImg.IsUnpacked(ctx, i.snapshotter); err != nil || !unpacked {
				return nil
			}
			diffIDs, err := platformImg.RootFS(ctx)
			if err != nil {
				return nil
			}
			for next := identity.ChainID(diffIDs).String(); next != ""; {
				if _, ok := snapshots[next]; ok {
					break
				}
				info, err := sn.Stat(ctx, next)
				if err != nil {
					break
				}
				snapshots[next] = struct{}{}
				next = info.Parent
			}
			return nil
		}); err != nil {
			log.G(ctx).WithFields(log.Fields{
				"error": err,
				"image": img.Name,
			}).Warn("failed to list image snapshots for build result disk usage")
		}
	}
	return snapshots, nil
}
