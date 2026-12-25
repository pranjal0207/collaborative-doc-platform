// Package ordering gives each document a version counter so concurrent writers cannot silently overwrite each other.
package ordering

import (
	"fmt"
	"sync"
)

// ConflictError reports that the writer's base version is stale.
type ConflictError struct{ Base, Current uint64 }

func (e *ConflictError) Error() string {
	return fmt.Sprintf("conflict: edit based on version %d but document is at version %d", e.Base, e.Current)
}

// Doc is the content plus the version it is at; the zero value is an empty document at version 0.
type Doc struct {
	mu      sync.Mutex
	version uint64
	content string
}

// Apply replaces the content only if base equals the current version, and returns the new version.
// Otherwise it returns a *ConflictError carrying the current version and changes nothing.
func (d *Doc) Apply(base uint64, content string) (uint64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if base != d.version {
		return d.version, &ConflictError{Base: base, Current: d.version}
	}
	d.version++
	d.content = content
	return d.version, nil
}

// Snapshot returns the current version and content.
func (d *Doc) Snapshot() (uint64, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.version, d.content
}
