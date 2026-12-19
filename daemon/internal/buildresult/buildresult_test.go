package buildresult

import (
	"encoding/json"
	"testing"

	"github.com/opencontainers/go-digest"
	"gotest.tools/v3/assert"
	is "gotest.tools/v3/assert/cmp"
)

func TestRecord(t *testing.T) {
	config := []byte(`{"architecture":"arm64","os":"linux","config":{"Cmd":["sh"]}}`)

	record, err := NewRecord(config, Source{Snapshot: "snap"})
	assert.NilError(t, err)

	// The record is the image config with the source added.
	var want, got map[string]any
	assert.NilError(t, json.Unmarshal(config, &want))
	assert.NilError(t, json.Unmarshal(record, &got))
	assert.Check(t, is.DeepEqual(got["moby.build-result"], map[string]any{"snapshot": "snap"}))
	delete(got, "moby.build-result")
	assert.Check(t, is.DeepEqual(got, want))

	// The record of an empty filesystem differs from one with a snapshot.
	empty, err := NewRecord(config, Source{})
	assert.NilError(t, err)
	assert.Check(t, digest.FromBytes(empty) != digest.FromBytes(record))
}

func TestRecordInvalid(t *testing.T) {
	_, err := NewRecord([]byte(`null`), Source{})
	assert.Check(t, is.ErrorContains(err, "null image config"))

	_, err = NewRecord([]byte(`[]`), Source{})
	assert.Check(t, is.ErrorContains(err, "invalid image config"))
}
