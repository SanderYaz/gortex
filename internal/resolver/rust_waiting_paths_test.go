package resolver

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRustPathMeans(t *testing.T) {
	names := map[string]bool{"Circle": false, "Square": true}
	for _, tc := range []struct {
		target         string
		variant, meant bool
	}{
		{"crate::shapes::Circle", false, true},
		{"Circle::Small", false, true},
		{"rust_variant::Circle::Small.size", true, true},
		{"rust_variant_enum::Circle", true, true},
		{"Circle", false, false}, // the pass over the names of the file finds it
		{"Square", false, true},  // nothing has looked for names below the file
		{"crate::shapes::CircleArea", false, false},
		{"std::shapes::Circle", false, false},
		{"import::shapes::Circle", false, false},
	} {
		variant, meant := rustPathMeans(tc.target, names)
		require.Equal(t, [2]bool{tc.variant, tc.meant}, [2]bool{variant, meant}, tc.target)
	}
}
