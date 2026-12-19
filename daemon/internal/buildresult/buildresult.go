// Package buildresult defines build results: the filesystem and image config
// produced by a build exported with create-image=false, from which containers
// can be created without an image.
package buildresult

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/opencontainers/go-digest"
)

const (
	// RefPrefix marks a build result in place of an image reference, for
	// example "@build:sha256:…".
	RefPrefix = "@build:"

	// LeaseLabel is set on the containerd leases that keep a build result
	// alive: the lease of the build that produced it, and the lease of each
	// container created from it. Its value is the digest of the result record.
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

// ParseRef parses ref as a build result reference. It returns false if ref
// is not a build result reference, and an error if it is one but its digest
// is malformed.
func ParseRef(ref string) (digest.Digest, bool, error) {
	v, ok := strings.CutPrefix(ref, RefPrefix)
	if !ok {
		return "", false, nil
	}
	dgst, err := digest.Parse(v)
	if err != nil {
		return "", true, fmt.Errorf("invalid build result reference %q: %w", ref, err)
	}
	return dgst, true, nil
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

// ParseRecord splits a result record into the image config and the Source.
func ParseRecord(dt []byte) ([]byte, Source, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(dt, &m); err != nil {
		return nil, Source{}, fmt.Errorf("invalid build result record: %w", err)
	}
	v, ok := m[recordField]
	if !ok {
		return nil, Source{}, errors.New("invalid build result record: missing " + recordField)
	}
	var src Source
	if err := json.Unmarshal(v, &src); err != nil {
		return nil, Source{}, fmt.Errorf("invalid build result record: %w", err)
	}
	delete(m, recordField)
	config, err := json.Marshal(m)
	if err != nil {
		return nil, Source{}, err
	}
	return config, src, nil
}
