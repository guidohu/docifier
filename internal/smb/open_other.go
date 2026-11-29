//go:build !linux

package smb

// openTracker is a no-op outside Linux (where Samba runs anyway): files are
// judged by the quiet period alone.
type openTracker struct{}

func newOpenTracker() *openTracker        { return &openTracker{} }
func (t *openTracker) Watch(string)       {}
func (t *openTracker) IsOpen(string) bool { return false }
func (t *openTracker) Close()             {}
