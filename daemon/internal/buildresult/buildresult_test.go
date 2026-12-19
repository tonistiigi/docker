package buildresult

import (
	"encoding/json"
	"testing"

	"github.com/opencontainers/go-digest"
	"gotest.tools/v3/assert"
	is "gotest.tools/v3/assert/cmp"
)

func TestParseRef(t *testing.T) {
	dgst := digest.FromString("record")

	for _, tc := range []struct {
		ref    string
		ok     bool
		err    string
		expect digest.Digest
	}{
		{ref: RefPrefix + dgst.String(), ok: true, expect: dgst},
		{ref: "alpine"},
		{ref: "sha256:" + dgst.Encoded()},
		{ref: "@build:sha256:xyz", ok: true, err: "invalid checksum digest length"},
		{ref: "@build:", ok: true, err: "invalid checksum digest format"},
	} {
		t.Run(tc.ref, func(t *testing.T) {
			v, ok, err := ParseRef(tc.ref)
			assert.Check(t, is.Equal(ok, tc.ok))
			if tc.err != "" {
				assert.Check(t, is.ErrorContains(err, tc.err))
				return
			}
			assert.NilError(t, err)
			assert.Check(t, is.Equal(v, tc.expect))
		})
	}
}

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

func TestParseRecord(t *testing.T) {
	config := []byte(`{"architecture":"arm64","os":"linux","config":{"Cmd":["sh"]}}`)

	for _, src := range []Source{{Snapshot: "snap"}, {}} {
		record, err := NewRecord(config, src)
		assert.NilError(t, err)

		gotConfig, gotSrc, err := ParseRecord(record)
		assert.NilError(t, err)
		assert.Check(t, is.DeepEqual(gotSrc, src))

		var want, got map[string]any
		assert.NilError(t, json.Unmarshal(config, &want))
		assert.NilError(t, json.Unmarshal(gotConfig, &got))
		assert.Check(t, is.DeepEqual(got, want))
	}

	// An image config is not a result record.
	_, _, err := ParseRecord(config)
	assert.Check(t, is.ErrorContains(err, "missing moby.build-result"))
}
