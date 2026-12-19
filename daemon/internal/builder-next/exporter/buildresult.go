package exporter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/containerd/containerd/v2/core/content"
	"github.com/containerd/containerd/v2/core/leases"
	"github.com/containerd/log"
	"github.com/containerd/platforms"
	"github.com/moby/buildkit/cache"
	"github.com/moby/buildkit/exporter"
	"github.com/moby/buildkit/exporter/containerimage/exptypes"
	"github.com/moby/buildkit/identity"
	"github.com/moby/buildkit/session"
	"github.com/moby/buildkit/util/leaseutil"
	"github.com/moby/buildkit/util/system"
	"github.com/moby/moby/v2/daemon/internal/buildresult"
	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

const (
	// optKeyCreateImage set to false produces a build result instead of an image.
	optKeyCreateImage = "create-image"
	// optKeyKeepaliveSession names the session that keeps the build result
	// alive. Without it, the build's own session is used.
	optKeyKeepaliveSession = "keepalive-session"

	// keyCacheSnapshot is the BuildKit cache metadata key holding the
	// snapshot key of a cache record.
	keyCacheSnapshot = "cache.snapshot"

	keepaliveSessionTimeout = 10 * time.Second
)

// BuildResultOpt holds what the exporter needs to produce build results.
type BuildResultOpt struct {
	SessionManager *session.Manager
	LeaseManager   leases.Manager
	// Snapshotter is the name of the snapshotter holding the build cache.
	Snapshotter string
}

// parseCreateImage removes the build result attributes from attrs. It
// returns ok=false when the export should produce an image as usual.
func parseCreateImage(attrs map[string]string) (keepaliveSession string, ok bool, _ error) {
	v, has := attrs[optKeyCreateImage]
	keepaliveSession = attrs[optKeyKeepaliveSession]
	delete(attrs, optKeyCreateImage)
	delete(attrs, optKeyKeepaliveSession)
	if !has {
		return "", false, nil
	}
	createImage, err := strconv.ParseBool(v)
	if err != nil {
		return "", false, fmt.Errorf("invalid value %q for %s: %w", v, optKeyCreateImage, err)
	}
	if createImage {
		return "", false, nil
	}
	if push, _ := strconv.ParseBool(attrs[string(exptypes.OptKeyPush)]); push {
		return "", false, fmt.Errorf("%s=false cannot be combined with %s=true", optKeyCreateImage, exptypes.OptKeyPush)
	}
	return keepaliveSession, true, nil
}

type buildResultExporterInstance struct {
	id               int
	attrs            map[string]string
	opt              BuildResultOpt
	content          content.Store
	keepaliveSession string
}

func (e *buildResultExporterInstance) ID() int {
	return e.id
}

func (e *buildResultExporterInstance) Name() string {
	return "exporting to build result"
}

func (e *buildResultExporterInstance) Config() *exporter.Config {
	return exporter.NewConfig()
}

func (e *buildResultExporterInstance) Type() string {
	return Moby
}

func (e *buildResultExporterInstance) Attrs() map[string]string {
	return e.attrs
}

func (e *buildResultExporterInstance) Export(ctx context.Context, src *exporter.Source, buildInfo exporter.ExportBuildInfo) (map[string]string, exporter.FinalizeFunc, exporter.DescriptorReference, error) {
	ps, err := exptypes.ParsePlatforms(src.Metadata)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(ps.Platforms) != 1 {
		return nil, nil, nil, fmt.Errorf("%s=false requires a single platform, got %d", optKeyCreateImage, len(ps.Platforms))
	}
	p := ps.Platforms[0]
	if p.Platform.OS != "linux" {
		return nil, nil, nil, fmt.Errorf("%s=false is only supported for linux, got %s", optKeyCreateImage, platforms.Format(p.Platform))
	}

	ref := src.Ref
	if src.Refs != nil {
		ref, _ = src.FindRef(p.ID)
	}

	config, err := buildResultConfig(exptypes.ParseKey(src.Metadata, exptypes.ExporterImageConfigKey, &p), p.Platform)
	if err != nil {
		return nil, nil, nil, err
	}

	var bsrc buildresult.Source
	if ref != nil {
		snapshot, err := materialize(ctx, ref, session.NewGroup(buildInfo.SessionID))
		if err != nil {
			return nil, nil, nil, err
		}
		bsrc = buildresult.Source{Snapshot: snapshot}
	}

	record, err := buildresult.NewRecord(config, bsrc)
	if err != nil {
		return nil, nil, nil, err
	}
	dgst := digest.FromBytes(record)

	if err := e.keepAlive(ctx, buildInfo.SessionID, dgst, record, bsrc.Snapshot); err != nil {
		return nil, nil, nil, err
	}

	return map[string]string{
		exptypes.ExporterImageDigestKey: dgst.String(),
	}, nil, nil, nil
}

// keepAlive stores the result record, which references the snapshot, and
// holds it in a lease that is deleted when the keepalive session ends.
func (e *buildResultExporterInstance) keepAlive(ctx context.Context, buildSessionID string, dgst digest.Digest, record []byte, snapshot string) (retErr error) {
	sessionID := e.keepaliveSession
	if sessionID == "" {
		sessionID = buildSessionID
	}
	// The keepalive session is opened by the client next to the build, and a
	// cached build can reach the export before it is registered.
	getCtx, cancel := context.WithTimeoutCause(ctx, keepaliveSessionTimeout, fmt.Errorf("keepalive session %s not found", sessionID))
	caller, err := e.opt.SessionManager.Get(getCtx, sessionID, false)
	cancel()
	if err != nil {
		return err
	}

	// The lease is temporary so that BuildKit deletes it on the next start if
	// the daemon stops before the session ends.
	l, err := e.opt.LeaseManager.Create(ctx, leases.WithID(buildresult.ExporterLeasePrefix+identity.NewID()), leaseutil.MakeTemporary, leases.WithLabel(buildresult.LeaseLabel, dgst.String()))
	if err != nil {
		return err
	}
	release := func(ctx context.Context) {
		if err := e.opt.LeaseManager.Delete(ctx, l); err != nil {
			log.G(ctx).WithError(err).WithField("lease", l.ID).Warn("failed to release build result")
		}
	}
	defer func() {
		if retErr != nil {
			release(context.WithoutCancel(ctx))
		}
	}()

	var opts []content.Opt
	if snapshot != "" {
		opts = append(opts, content.WithLabels(map[string]string{
			buildresult.SnapshotLabel(e.opt.Snapshotter): snapshot,
		}))
	}
	desc := ocispec.Descriptor{
		MediaType: ocispec.MediaTypeImageConfig,
		Digest:    dgst,
		Size:      int64(len(record)),
	}
	if err := content.WriteBlob(leases.WithLease(ctx, l.ID), e.content, "build-result-"+dgst.String(), bytes.NewReader(record), desc, opts...); err != nil {
		return err
	}

	// The export request ends long before the keepalive session does, so the
	// watch must not depend on the request context.
	releaseCtx := context.WithoutCancel(ctx)
	context.AfterFunc(caller.Context(releaseCtx), func() {
		release(releaseCtx)
	})
	return nil
}

// materialize makes sure ref is a single committed snapshot on disk and
// returns its key.
func materialize(ctx context.Context, ref cache.ImmutableRef, s session.Group) (string, error) {
	if err := ref.Finalize(ctx); err != nil {
		return "", err
	}
	if err := ref.Extract(ctx, s); err != nil {
		return "", err
	}
	// Older BuildKit releases did not record the snapshot key; it then
	// equals the cache record ID.
	if v := ref.GetString(keyCacheSnapshot); v != "" {
		return v, nil
	}
	return ref.ID(), nil
}

// buildResultConfig returns the image config for a build result: the config
// produced by the build, or a default one, without layers.
func buildResultConfig(dt []byte, p ocispec.Platform) ([]byte, error) {
	if len(dt) == 0 {
		img := ocispec.Image{Platform: p}
		img.Config.WorkingDir = "/"
		img.Config.Env = []string{"PATH=" + system.DefaultPathEnv(p.OS)}
		var err error
		if dt, err = json.Marshal(img); err != nil {
			return nil, err
		}
	}

	var m map[string]json.RawMessage
	if err := json.Unmarshal(dt, &m); err != nil {
		return nil, fmt.Errorf("invalid image config for build result: %w", err)
	}
	if m == nil {
		return nil, errors.New("invalid null image config for build result")
	}
	var img ocispec.Image
	if err := json.Unmarshal(dt, &img); err != nil {
		return nil, fmt.Errorf("invalid image config for build result: %w", err)
	}
	if img.OS == "" || img.Architecture == "" {
		for k, v := range map[string]string{"os": p.OS, "architecture": p.Architecture, "variant": p.Variant} {
			if v == "" {
				continue
			}
			b, err := json.Marshal(v)
			if err != nil {
				return nil, err
			}
			m[k] = b
		}
	}

	// The build's config can carry the layers of the base image. A build
	// result has no layers.
	rootfs, err := json.Marshal(ocispec.RootFS{Type: "layers", DiffIDs: []digest.Digest{}})
	if err != nil {
		return nil, err
	}
	m["rootfs"] = rootfs
	return json.Marshal(m)
}
