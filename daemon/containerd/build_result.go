package containerd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/containerd/containerd/v2/core/content"
	cerrdefs "github.com/containerd/errdefs"
	"github.com/containerd/platforms"
	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
	"github.com/moby/moby/v2/daemon/internal/buildresult"
	"github.com/moby/moby/v2/daemon/internal/image"
	"github.com/moby/moby/v2/errdefs"
	"github.com/opencontainers/go-digest"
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
