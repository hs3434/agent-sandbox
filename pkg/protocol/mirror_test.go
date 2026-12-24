package protocol

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// TestProtoVersionMirrorPinsTheCompanionCopy guards the one intentional
// duplication in the codebase: pkg/companion mirrors ProtoVersion without
// importing the protocol codec (its vocabulary is shared, its framing is
// server-side). If either side changes alone, handshakes mismatch forever —
// the deployer's only reinstall trigger goes dead. This test fails when the
// mirror drifts, pointing at both files.
func TestProtoVersionMirrorPinsTheCompanionCopy(t *testing.T) {
	ours := ProtoVersion

	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "../companion/companion.go", nil, 0)
	if err != nil {
		t.Fatalf("parse companion.go: %v", err)
	}
	mirror := ""
	ast.Inspect(f, func(n ast.Node) bool {
		if vs, ok := n.(*ast.ValueSpec); ok {
			for _, name := range vs.Names {
				if name.Name == "ProtoVersion" {
					if lit, ok := vs.Values[0].(*ast.BasicLit); ok {
						mirror = strings.Trim(lit.Value, `"`)
					}
				}
			}
		}
		return true
	})
	if mirror == "" {
		t.Fatal("companion.go no longer declares ProtoVersion — update this guard")
	}
	if mirror != ours {
		t.Fatalf("ProtoVersion mirror drift: protocol=%q companion=%q — bump BOTH or the handshake mismatch bricks redeploys", ours, mirror)
	}
}
