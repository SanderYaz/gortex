package languages

import (
	"strconv"

	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/parser"
	sitter "github.com/zzet/gortex/internal/parser/tsitter"
)

// emitJavaRemainingAnnotations links every annotation that the passes over the
// declarations left out: on constructors, fields, parameters, local variables,
// enum constants, record components, packages and types in an expression, and
// inside another annotation. The edge starts at the declaration the annotation
// stands on or, if that has no node, at the nearest one around it.
func emitJavaRemainingAnnotations(annotations []*sitter.Node, src []byte, filePath, fileID string, result *parser.ExtractionResult, seen map[string]bool) {
	var ids map[string]string
	for _, n := range annotations {
		a := javaAnnotationOf(n, src)
		if a.name == "" || seen[a.site()] {
			continue
		}
		if ids == nil {
			ids = make(map[string]string, len(result.Nodes))
			for _, d := range result.Nodes {
				if key := javaDeclarationKey(d.StartLine, d.Name); ids[key] == "" && !graph.IsAnnotationNode(d) {
					ids[key] = d.ID
				}
			}
		}
		owners := []string{fileID}
		for decl := n.Parent(); decl != nil; decl = decl.Parent() {
			if found := javaDeclaredIDs(decl, src, ids); len(found) > 0 {
				owners = found
				break
			}
		}
		for _, id := range owners {
			emitJavaAnnotationEdges([]javaAnnotation{a}, id, filePath, result, seen)
		}
	}
}

// javaDeclaredIDs returns the node IDs of what decl declares. A field
// declaration can declare several names.
func javaDeclaredIDs(decl *sitter.Node, src []byte, ids map[string]string) []string {
	line := int(decl.StartPoint().Row) + 1
	var names []string
	switch decl.Type() {
	case "class_declaration", "interface_declaration", "enum_declaration", "record_declaration",
		"annotation_type_declaration", "method_declaration", "annotation_type_element_declaration",
		"enum_constant", "formal_parameter":
		names = append(names, javaIdentifierName(decl, src))
	case "constructor_declaration", "compact_constructor_declaration":
		names = append(names, javaIdentifierName(decl, src)+".<init>")
	case "field_declaration", "constant_declaration", "spread_parameter":
		for i, _nc := 0, int(decl.NamedChildCount()); i < _nc; i++ {
			if c := decl.NamedChild(i); c.Type() == "variable_declarator" {
				names = append(names, javaIdentifierName(c, src))
			}
		}
	}
	var found []string
	for _, name := range names {
		if id := ids[javaDeclarationKey(line, name)]; id != "" {
			found = append(found, id)
		}
	}
	return found
}

func javaDeclarationKey(line int, name string) string {
	return strconv.Itoa(line) + "|" + name
}
