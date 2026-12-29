package languages

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zzet/gortex/internal/graph"
)

func TestJavaAnnotationsHaveAnEdgeEverywhere(t *testing.T) {
	const src = `@OnPackage
package app;

@OnType
class Shape {
    @OnField
    int width, height;

    @OnConstructor
    Shape(@OnParameter int width) {
        @OnLocal
        int local = width;
        Runnable r = new @OnCreation Runnable() {
            @OnAnonymous
            public void run() {}
        };
    }

    @OnMethod
    @Outer({@Inner, @Inner(2)})
    void area(@OnRest int... sizes) {}

    @OnMember
    class Part {}
}

enum Kind {
    @OnConstant
    ROUND
}

record Point(@OnComponent int x) {
    @OnCompact
    Point {}
}

@interface Mark {
    @OnElement
    int value() default 0;
}
`
	res, err := NewJavaExtractor().Extract("a.java", []byte(src))
	require.NoError(t, err)
	var got []string
	for _, e := range res.Edges {
		if e.Kind == graph.EdgeAnnotated {
			got = append(got, strings.TrimPrefix(e.From, "a.java::")+" @"+strings.TrimPrefix(e.To, "annotation::java::"))
		}
	}
	slices.Sort(got)
	require.Equal(t, []string{
		"Kind.ROUND @OnConstant",
		"Mark @OnElement",
		"Part @OnMember",
		"Point.<init> @OnCompact",
		"Point.x @OnComponent",
		"Shape @OnType",
		"Shape.<init> @OnConstructor",
		"Shape.<init> @OnCreation",
		"Shape.<init> @OnLocal",
		"Shape.<init>#param:width@0 @OnParameter",
		"Shape.area @Inner",
		"Shape.area @OnMethod",
		"Shape.area @Outer",
		"Shape.area#param:sizes@0 @OnRest",
		"Shape.height @OnField",
		"Shape.run @OnAnonymous",
		"Shape.width @OnField",
		"a.java @OnPackage",
	}, slices.Compact(got))
}
