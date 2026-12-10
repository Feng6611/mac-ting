package ui

import "github.com/egoist/mygo"

type menuState struct {
	items map[string]*mygo.MenuItem
	last  map[string]bool
}

// MenuBar builds Ting's native macOS application menu bar.
func (a *App) MenuBar() *mygo.Menu {
	a.menu.items = map[string]*mygo.MenuItem{}
	a.menu.last = map[string]bool{}
	act := func(id, label string, fn func()) *mygo.MenuItem {
		it := &mygo.MenuItem{
			ID:    id,
			Label: label,
			Click: func(*mygo.MenuItem, *mygo.Window) {
				fn()
				a.invalidate()
			},
		}
		a.menu.items[id] = it
		return it
	}
	acc := func(it *mygo.MenuItem, accel string) *mygo.MenuItem {
		it.Accelerator = accel
		return it
	}
	return mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu},
		{Label: mFile, Submenu: []*mygo.MenuItem{
			acc(act("import-files", mImportFiles, a.triggerImportFiles), "CmdOrCtrl+O"),
			acc(act("import-folder", mImportFolder, a.triggerImportFolder), "CmdOrCtrl+Shift+O"),
			acc(act("new-project", mNewProject, func() { a.newProjM = textModalState{open: true} }), "CmdOrCtrl+N"),
			mygo.Separator(),
			acc(act("export", mExport, a.openExportModal), "CmdOrCtrl+E"),
			act("models", mModels, func() { a.modelsM.open = true; a.reloadModelsAndEnv() }),
			mygo.Separator(),
			{Role: mygo.RoleClose},
		}},
		{Role: mygo.RoleEditMenu},
		{Label: mPlayback, Submenu: []*mygo.MenuItem{
			acc(act("play-pause", mPlayPause, func() { a.player.PlayPause() }), "CmdOrCtrl+P"),
			acc(act("seek-back", mSeekBack, func() { a.player.SeekDelta(-5000) }), "CmdOrCtrl+["),
			acc(act("seek-fwd", mSeekForward, func() { a.player.SeekDelta(5000) }), "CmdOrCtrl+]"),
			mygo.Separator(),
			act("loop-seg", mLoopSegment, a.toggleSegmentLoop),
			act("follow-play", mFollowPlay, func() { a.followPlay = !a.followPlay }),
		}},
		{Role: mygo.RoleWindowMenu},
	})
}

func (a *App) syncMenu() {
	if a.menu.items == nil {
		return
	}
	hasRec := a.detail != nil
	hasTr := hasRec && a.detail.ActiveTranscript != nil
	state := map[string]bool{
		"export":     hasTr,
		"play-pause": hasRec && a.detail.Recording.AudioPath != "",
		"seek-back":  hasRec && a.detail.Recording.AudioPath != "",
		"seek-fwd":   hasRec && a.detail.Recording.AudioPath != "",
		"loop-seg":   hasTr,
	}
	for id, on := range state {
		if prev, ok := a.menu.last[id]; ok && prev == on {
			continue
		}
		a.menu.last[id] = on
		if it := a.menu.items[id]; it != nil {
			it.SetEnabled(on)
		}
	}
}
