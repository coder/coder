package testutil

// Cleanup registers fn to run when the test and all its subtests complete,
// exactly as t.Cleanup does, and lets go of fn once it has run.
//
// The testing package keeps the cleanup functions of a test after it has
// called them, and it keeps every parallel test reachable until the test
// binary exits. A cleanup function refers to what it closes, so a server
// that a test closed in a cleanup stays in memory for the rest of the
// package's run. Test helpers must register their cleanups with this
// function instead of t.Cleanup, so that what a test built can be freed
// when the test ends.
func Cleanup(t interface{ Cleanup(func()) }, fn func()) {
	t.Cleanup(func() {
		f := fn
		fn = nil
		f()
	})
}
