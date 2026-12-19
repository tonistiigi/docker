package build

import (
	"archive/tar"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	bkclient "github.com/moby/buildkit/client"
	"github.com/moby/buildkit/client/llb"
	"github.com/moby/buildkit/session"
	containertypes "github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/moby/moby/v2/internal/testutil"
	"github.com/moby/moby/v2/internal/testutil/request"
	"gotest.tools/v3/assert"
	is "gotest.tools/v3/assert/cmp"
	"gotest.tools/v3/poll"
	"gotest.tools/v3/skip"
)

// TestBuildResult builds with create-image=false and creates a container from
// the build result, without creating an image.
func TestBuildResult(t *testing.T) {
	skip.If(t, testEnv.DaemonInfo.OSType != "linux", "build results are only supported for linux")
	skip.If(t, !testEnv.UsingSnapshotter(), "build results require the containerd image store")

	ctx := testutil.StartSpan(baseContext, t)
	apiClient := testEnv.APIClient()

	bc, err := bkclient.New(ctx, apiClient.DaemonHost())
	assert.NilError(t, err)
	defer bc.Close()

	keepalive, err := session.NewSession(ctx, "build-result-keepalive")
	assert.NilError(t, err)
	go keepalive.Run(context.WithoutCancel(ctx), bc.Dialer())
	defer keepalive.Close()

	images, err := apiClient.ImageList(ctx, client.ImageListOptions{All: true})
	assert.NilError(t, err)

	solve := func(keepaliveSession, path string) string {
		t.Helper()
		def, err := llb.Scratch().File(llb.Mkfile(path, 0o644, []byte("hello "+t.Name()))).Marshal(ctx)
		assert.NilError(t, err)
		resp, err := bc.Solve(ctx, def, bkclient.SolveOpt{
			Exports: []bkclient.ExportEntry{{
				Type:  "moby",
				Attrs: map[string]string{"create-image": "false", "keepalive-session": keepaliveSession},
			}},
		}, nil)
		assert.NilError(t, err)
		dgst := resp.ExporterResponse["containerimage.digest"]
		assert.Assert(t, dgst != "")
		return dgst
	}

	dgst := solve(keepalive.ID(), "/hello")
	ref := "@build:" + dgst
	assert.Check(t, is.Equal(solve(keepalive.ID(), "/hello"), dgst), "a cached build returns the same build result")
	// No container is created from this build result.
	unusedRef := "@build:" + solve(keepalive.ID(), "/unused")

	create := func(c client.APIClient, ref string) (client.ContainerCreateResult, error) {
		return c.ContainerCreate(ctx, client.ContainerCreateOptions{
			Config: &containertypes.Config{Image: ref, Cmd: []string{"/hello"}},
		})
	}

	t.Run("older API version", func(t *testing.T) {
		_, err := create(request.NewAPIClient(t, client.WithAPIVersion("1.57")), ref)
		assert.Check(t, cerrdefs.IsInvalidArgument(err))
		assert.Check(t, is.ErrorContains(err, "invalid reference format"))
	})

	ctr, err := create(apiClient, ref)
	assert.NilError(t, err)
	defer apiClient.ContainerRemove(ctx, ctr.ID, client.ContainerRemoveOptions{Force: true})

	inspect, err := apiClient.ContainerInspect(ctx, ctr.ID, client.ContainerInspectOptions{})
	assert.NilError(t, err)
	assert.Check(t, is.Equal(inspect.Container.Config.Image, ref))
	assert.Check(t, is.Equal(inspect.Container.Image, dgst))

	list, err := apiClient.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: make(client.Filters).Add("id", ctr.ID)})
	assert.NilError(t, err)
	assert.Assert(t, is.Len(list.Items, 1))
	assert.Check(t, is.Equal(list.Items[0].Image, ref))

	assert.Check(t, is.Equal(readFile(ctx, t, apiClient, ctr.ID, "/hello"), "hello "+t.Name()))

	after, err := apiClient.ImageList(ctx, client.ImageListOptions{All: true})
	assert.NilError(t, err)
	assert.Check(t, is.Len(after.Items, len(images.Items)), "no image is created")

	_, err = apiClient.ContainerCommit(ctx, ctr.ID, client.ContainerCommitOptions{})
	assert.Check(t, cerrdefs.IsInvalidArgument(err))
	assert.Check(t, is.ErrorContains(err, "created from a build result"))

	// The build results are released when the keepalive session ends; the
	// daemon notices through the session health check.
	assert.NilError(t, keepalive.Close())
	poll.WaitOn(t, func(poll.LogT) poll.Result {
		c, err := create(apiClient, unusedRef)
		if err == nil {
			_, _ = apiClient.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true})
			return poll.Continue("build result still available")
		}
		if cerrdefs.IsNotFound(err) {
			return poll.Success()
		}
		return poll.Error(err)
	}, poll.WithDelay(time.Second), poll.WithTimeout(60*time.Second))

	// The container keeps the build result it was created from alive.
	ctr2, err := create(apiClient, ref)
	assert.NilError(t, err)
	defer apiClient.ContainerRemove(ctx, ctr2.ID, client.ContainerRemoveOptions{Force: true})
	assert.Check(t, is.Equal(readFile(ctx, t, apiClient, ctr2.ID, "/hello"), "hello "+t.Name()))

	// Build cache used by the container is kept by a normal prune. When it is
	// removed, the container still has its files.
	_, err = apiClient.BuildCachePrune(ctx, client.BuildCachePruneOptions{})
	assert.NilError(t, err)
	du, err := apiClient.DiskUsage(ctx, client.DiskUsageOptions{BuildCache: true, Verbose: true})
	assert.NilError(t, err)
	var found, shared bool
	for _, r := range du.BuildCache.Items {
		if strings.Contains(r.Description, "mkfile /hello") {
			found = true
			shared = r.Shared
		}
	}
	assert.Check(t, found, "build cache used by the container is kept by prune")
	assert.Check(t, shared, "build cache used by the container is shared")

	_, err = apiClient.BuildCachePrune(ctx, client.BuildCachePruneOptions{All: true})
	assert.NilError(t, err)
	assert.Check(t, is.Equal(readFile(ctx, t, apiClient, ctr.ID, "/hello"), "hello "+t.Name()))

	// The build result is gone with the last container created from it.
	for _, id := range []string{ctr.ID, ctr2.ID} {
		_, err = apiClient.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true})
		assert.NilError(t, err)
	}
	_, err = create(apiClient, ref)
	assert.Check(t, cerrdefs.IsNotFound(err), "%v", err)

	// The build result record keeps the filesystem when the build cache is
	// removed before a container is created.
	keepalive2, err := session.NewSession(ctx, "build-result-keepalive-2")
	assert.NilError(t, err)
	go keepalive2.Run(context.WithoutCancel(ctx), bc.Dialer())
	defer keepalive2.Close()
	prunedRef := "@build:" + solve(keepalive2.ID(), "/pruned")
	// The solve releases its cache references in the background, and prune
	// skips records that are still referenced.
	poll.WaitOn(t, func(poll.LogT) poll.Result {
		if _, err := apiClient.BuildCachePrune(ctx, client.BuildCachePruneOptions{All: true}); err != nil {
			return poll.Error(err)
		}
		du, err := apiClient.DiskUsage(ctx, client.DiskUsageOptions{BuildCache: true, Verbose: true})
		if err != nil {
			return poll.Error(err)
		}
		for _, r := range du.BuildCache.Items {
			if strings.Contains(r.Description, "mkfile /pruned") {
				return poll.Continue("build cache of the build result not removed yet")
			}
		}
		return poll.Success()
	}, poll.WithDelay(100*time.Millisecond), poll.WithTimeout(30*time.Second))
	ctr3, err := create(apiClient, prunedRef)
	assert.NilError(t, err)
	defer apiClient.ContainerRemove(ctx, ctr3.ID, client.ContainerRemoveOptions{Force: true})
	assert.Check(t, is.Equal(readFile(ctx, t, apiClient, ctr3.ID, "/pruned"), "hello "+t.Name()))
}

func readFile(ctx context.Context, t *testing.T, apiClient client.APIClient, containerID, path string) string {
	t.Helper()
	res, err := apiClient.CopyFromContainer(ctx, containerID, client.CopyFromContainerOptions{SourcePath: path})
	assert.NilError(t, err)
	defer res.Content.Close()
	tr := tar.NewReader(res.Content)
	_, err = tr.Next()
	assert.NilError(t, err)
	dt, err := io.ReadAll(tr)
	assert.NilError(t, err)
	return string(dt)
}
