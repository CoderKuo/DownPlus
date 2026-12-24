//go:build race

package plugins

// ThreadSanitizer reserves a very large virtual arena at startup. The normal
// Go heap, stack, time and concurrency limits still apply to race builds.
func raceBuild() bool { return true }
