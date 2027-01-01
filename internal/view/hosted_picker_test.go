package view

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/rainforest/locales"
)

func TestHostedPickerDismissalReturnsToParent(t *testing.T) {
	for _, backup := range []bool{false, true} {
		for _, backdrop := range []bool{false, true} {
			h := openReview(t, t.TempDir())
			parent := &h.app.pages.review.open
			if backup {
				*parent = false
				h.app.router.Push("/backup")
				h.app.backup.open = true
				parent = &h.app.backup.open
			}
			h.app.openPicker("", func(string) {})
			h.drain()
			h.wantText(locales.PickerTitle())

			dismiss := func() {
				if backdrop {
					h.tt.ClickAt(2, 2)
				} else {
					h.tt.Key(0, ui.KeyEscape)
				}
				h.drain()
			}
			dismiss()
			if h.app.picker.open || !*parent {
				t.Fatalf("backup=%v backdrop=%v: picker=%v parent=%v after dismissing picker", backup, backdrop, h.app.picker.open, *parent)
			}
			dismiss()
			if *parent {
				t.Fatalf("backup=%v backdrop=%v: parent still open after second dismissal", backup, backdrop)
			}
		}
	}
}
