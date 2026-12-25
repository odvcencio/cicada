package edit

import (
	"testing"

	"m31labs.dev/cicada/notation"
)

func TestWorkingCachesFollowExactRevision(t *testing.T) {
	compiler := &stagedCompiler{}
	parses := 0
	ctx := &Context{Source: []byte("entry"), Options: Options{Path: "main.cicada", Compiler: compiler,
		ParseProject: func([]byte, map[string][]byte) (*notation.Score, []notation.Diagnostic, error) {
			parses++
			return &notation.Score{}, nil, nil
		}}}
	check := func(want int) {
		t.Helper()
		if _, _, err := ctx.ParseProject(); err != nil {
			t.Fatal(err)
		}
		if _, err := ctx.CurrentPlan(); err != nil {
			t.Fatal(err)
		}
		if parses != want || compiler.calls != want {
			t.Fatalf("parses=%d compiles=%d want %d", parses, compiler.calls, want)
		}
	}
	check(1)
	check(1)
	ctx.Source[0] = 'E'
	check(2)
	ctx.AddFile(File{Path: "part.cicada", After: []byte("one")})
	check(3)
	ctx.AddFile(File{Path: "part.cicada", After: []byte("two")})
	check(4)
	ctx.Options.Edition = 2
	check(5)
}
