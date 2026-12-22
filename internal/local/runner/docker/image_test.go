package docker

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestImageTagFallsBackToTheModuleRelease(t *testing.T) {
	for _, tc := range []struct{ stamped, module, want string }{
		{"0.14.0", "", "0.14.0"},
		{"0.14.0", "v0.15.0", "0.14.0"},
		{devTag, "v0.14.0", "0.14.0"},
		{devTag, "(devel)", devTag},
		{devTag, "", devTag},
		{devTag, "v0.14.0+dirty", devTag},
		{devTag, "v0.14.1-0.20261221150000-b75c63f00000", devTag},
	} {
		require.Equal(t, tc.want, imageTag(tc.stamped, tc.module), "%+v", tc)
	}
}
