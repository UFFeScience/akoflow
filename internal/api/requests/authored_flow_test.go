package requests

import (
	"github.com/stretchr/testify/require"
	"path/filepath"
	"testing"
)

func TestAuthoredOperatorRoundTrip(t *testing.T) {
	paths, err := filepath.Glob("testdata/operators/*.yaml")
	require.NoError(t, err)
	require.Len(t, paths, 12)
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			w := readOperator(t, path)
			w.Spec.Activities[0].Run = "printf '%s' changed"
			before, err := w.YAML()
			require.NoError(t, err)
			require.NotContains(t, string(before), "command:")
			d, err := w.Domain()
			require.NoError(t, err)
			after, err := FromDomain(d).YAML()
			require.NoError(t, err)
			require.YAMLEq(t, string(before), string(after))
			for _, a := range d.Version.Activities {
				if a.Metadata["flowGenerated"] == true {
					require.NotContains(t, a.Metadata["flowScript"], "bash -c")
				}
			}
			if w.Name == "example-repeat" || w.Name == "example-foreach" {
				require.Len(t, d.Version.Activities, 3)
				for _, a := range d.Version.Activities {
					require.Equal(t, "printf '%s' changed", a.Metadata["flowScript"])
				}
			}
		})
	}
}
