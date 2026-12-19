package mobyexporter

import (
	"testing"

	"gotest.tools/v3/assert"
	is "gotest.tools/v3/assert/cmp"
)

func TestResolveCreateImage(t *testing.T) {
	e := &imageExporter{}

	_, err := e.Resolve(t.Context(), 0, map[string]string{"create-image": "true"})
	assert.NilError(t, err)

	for _, v := range []string{"false", "nope"} {
		_, err := e.Resolve(t.Context(), 0, map[string]string{"create-image": v})
		assert.Check(t, is.ErrorContains(err, "requires the containerd image store"), v)
	}
}
