// Command goanalyzers runs the repository's custom Go analyzers in one
// process, so the packages are loaded and type-checked once for all of them.
package main

import (
	"golang.org/x/tools/go/analysis/multichecker"

	"github.com/coder/coder/v2/scripts/intxcheck"
	"github.com/coder/paralleltestctx/pkg/paralleltestctx"
)

func main() {
	parallelTestCtx := paralleltestctx.Analyzer()
	// Repository helpers that return a context with a timeout.
	if err := parallelTestCtx.Flags.Set("custom-funcs", "testutil.Context,chatdTestContext"); err != nil {
		panic(err)
	}

	multichecker.Main(
		intxcheck.Analyzer,
		parallelTestCtx,
	)
}
