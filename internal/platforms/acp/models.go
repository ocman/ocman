package acpexec

import "strings"

// NormalizeModel drops the provider half of a "<provider>/<model>" reference.
func NormalizeModel(ref string) string {
	ref = strings.TrimSpace(ref)
	if _, slug, ok := strings.Cut(ref, "/"); ok {
		return strings.TrimSpace(slug)
	}
	return ref
}
