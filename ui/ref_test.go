package ui

import "testing"

// A note is named by its task's seq whatever its file name, so a stored ref
// without the producer's numeric suffix is short too.
func TestRefCellNamesByTaskSeq(t *testing.T) {
	for _, c := range []struct{ ref, short string }{
		{"notes/a.md@0123456789abcdef", "note #7 · 01234567"},
		{"inbox/2026-12-06-long-slug--7.md@0123456789abcdef", "note #7 · 01234567"},
		{"refs/heads/faro/7-abcd1234@0123456789abcdef", "faro/7 · 01234567"},
		{"other@0123456789abcdef", "other · 01234567"},
	} {
		short, title := refCell(c.ref, 7)
		if short != c.short || title != c.ref {
			t.Errorf("refCell(%q) = %q, %q; want %q, the full ref", c.ref, short, title, c.short)
		}
	}
}
