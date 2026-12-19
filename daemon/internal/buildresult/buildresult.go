// Package buildresult defines build results: the filesystem and image config
// produced by a build exported with create-image=false, from which containers
// can be created without an image.
package buildresult

import (
	"encoding/json"
	"errors"
	"fmt"
)

const (
	// LeaseLabel is set on the containerd lease that keeps a build result
	// alive. Its value is the digest of the result record.
	LeaseLabel = "moby.build-result"

	// ExporterLeasePrefix starts the IDs of the leases created by the build
	// that produced a build result.
	ExporterLeasePrefix = "moby-build-result-"

	// recordField is the field of the result record that holds the Source.
	recordField = "moby.build-result"
)

// Source points to the filesystem of a build result.
type Source struct {
	// Snapshot is the key of the snapshot holding the build result's
	// filesystem. It is empty for an empty filesystem.
	Snapshot string `json:"snapshot,omitempty"`
}

// SnapshotLabel returns the label of the result record that holds the
// snapshot of the build result's filesystem, so that containerd keeps the
// snapshot for as long as it keeps the record.
func SnapshotLabel(snapshotter string) string {
	return "containerd.io/gc.ref.snapshot." + snapshotter
}

// NewRecord returns the result record for an image config and a Source. The
// digest of the record identifies the build result.
func NewRecord(config []byte, src Source) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(config, &m); err != nil {
		return nil, fmt.Errorf("invalid image config for build result: %w", err)
	}
	if m == nil {
		return nil, errors.New("invalid null image config for build result")
	}
	dt, err := json.Marshal(src)
	if err != nil {
		return nil, err
	}
	m[recordField] = dt
	return json.Marshal(m)
}
