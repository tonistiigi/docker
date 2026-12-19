package exporter

import (
	"encoding/json"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"gotest.tools/v3/assert"
	is "gotest.tools/v3/assert/cmp"
)

func TestBuildResultConfig(t *testing.T) {
	p := ocispec.Platform{OS: "linux", Architecture: "arm64", Variant: "v8"}

	t.Run("default", func(t *testing.T) {
		dt, err := buildResultConfig(nil, p)
		assert.NilError(t, err)
		var img ocispec.Image
		assert.NilError(t, json.Unmarshal(dt, &img))
		assert.Check(t, is.DeepEqual(img.Platform, p))
		assert.Check(t, is.Equal(img.Config.WorkingDir, "/"))
		assert.Check(t, is.Len(img.Config.Env, 1))
		assert.Check(t, is.Equal(img.RootFS.Type, "layers"))
		assert.Check(t, is.Len(img.RootFS.DiffIDs, 0))
	})

	t.Run("drops base layers, keeps other fields", func(t *testing.T) {
		in := `{"os":"linux","architecture":"amd64","config":{"Cmd":["sh"]},"rootfs":{"type":"layers","diff_ids":["sha256:aaaa"]},"moby.custom":1}`
		dt, err := buildResultConfig([]byte(in), p)
		assert.NilError(t, err)
		var m map[string]any
		assert.NilError(t, json.Unmarshal(dt, &m))
		assert.Check(t, is.Equal(m["architecture"], "amd64"), "platform from the config is kept")
		assert.Check(t, is.DeepEqual(m["rootfs"], map[string]any{"type": "layers", "diff_ids": []any{}}))
		assert.Check(t, is.DeepEqual(m["config"], map[string]any{"Cmd": []any{"sh"}}))
		assert.Check(t, is.Equal(m["moby.custom"], float64(1)))
	})

	t.Run("fills missing platform", func(t *testing.T) {
		dt, err := buildResultConfig([]byte(`{"config":{}}`), p)
		assert.NilError(t, err)
		var img ocispec.Image
		assert.NilError(t, json.Unmarshal(dt, &img))
		assert.Check(t, is.DeepEqual(img.Platform, p))
	})

	t.Run("invalid", func(t *testing.T) {
		_, err := buildResultConfig([]byte(`null`), p)
		assert.Check(t, is.ErrorContains(err, "null image config"))
	})
}

func TestParseCreateImage(t *testing.T) {
	for _, tc := range []struct {
		name      string
		attrs     map[string]string
		ok        bool
		keepalive string
		err       string
	}{
		{name: "image", attrs: map[string]string{"name": "foo"}},
		{name: "create-image=true", attrs: map[string]string{"create-image": "true", "keepalive-session": "s"}},
		{name: "build result", attrs: map[string]string{"create-image": "false"}, ok: true},
		{name: "keepalive", attrs: map[string]string{"create-image": "false", "keepalive-session": "s"}, ok: true, keepalive: "s"},
		{name: "push", attrs: map[string]string{"create-image": "false", "push": "true"}, err: "cannot be combined with push=true"},
		{name: "invalid", attrs: map[string]string{"create-image": "nope"}, err: "invalid value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keepalive, ok, err := parseCreateImage(tc.attrs)
			if tc.err != "" {
				assert.Check(t, is.ErrorContains(err, tc.err))
				return
			}
			assert.NilError(t, err)
			assert.Check(t, is.Equal(ok, tc.ok))
			assert.Check(t, is.Equal(keepalive, tc.keepalive))
			// The attributes are removed, so that the image exporter does not
			// see them.
			assert.Check(t, !hasKey(tc.attrs, "create-image"))
			assert.Check(t, !hasKey(tc.attrs, "keepalive-session"))
		})
	}
}

func hasKey(m map[string]string, k string) bool {
	_, ok := m[k]
	return ok
}
