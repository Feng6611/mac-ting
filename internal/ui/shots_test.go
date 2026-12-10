package ui

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestShots renders key UI states to PNGs when TING_SHOTS is set to a directory.
func TestShots(t *testing.T) {
	dir := os.Getenv("TING_SHOTS")
	if dir == "" {
		t.Skip("TING_SHOTS not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	save := func(tt *ui.Tester, name string) {
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	for _, dark := range []bool{false, true} {
		sfx := "light"
		if dark {
			sfx = "dark"
		}
		a, tt, _ := newTestApp(t)
		tt.SetDark(dark)
		a.player.SeekMs(14200, false)
		tt.Frame()
		tt.Frame()
		save(tt, "main-proofread-"+sfx)

		// Inline editing state
		a.beginEditSegment(a.detail.ActiveTranscript.Segments[1])
		tt.Frame()
		save(tt, "main-editing-"+sfx)
		a.cancelEditSegment()

		// Untranscribed recording state
		a.selectRecording("rec-3")
		tt.Frame()
		save(tt, "main-untranscribed-"+sfx)

		// Back to rec-1 for modals
		a.selectRecording("rec-1")
		tt.Frame()

		a.modelsM.open = true
		tt.Frame()
		save(tt, "modal-models-"+sfx)
		a.modelsM.open = false

		a.openExportModal()
		tt.Frame()
		save(tt, "modal-export-"+sfx)
		a.exportM.open = false
		tt.Frame()
	}
}
