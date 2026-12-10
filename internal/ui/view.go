package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"ting/internal/model"
)

// View builds the entire Ting native window.
func (a *App) View(c *ui.Context) {
	a.begin(c)
	vibrant := c.Vibrancy()
	if vibrant {
		c.Root().Background(ui.Transparent)
	}
	a.windowShortcuts(c)

	root := ui.Row(c.Key("root-row")).Fill().AlignItems(ui.Stretch)
	if files := root.DroppedFiles(); len(files) > 0 {
		dropped := append([]string(nil), files...)
		a.later(func() { a.importPaths(dropped) })
	}
	if root.FileDragOver() {
		root.Border(2, accent(c))
	}
	root.Children(func() {
		a.sidebarColumn(c, vibrant)
		a.mainColumn(c)
	})

	a.panels(c)
	a.syncMenu()
	a.runDeferred()
}

func (a *App) begin(c *ui.Context) {
	a.services = c.Services()
	a.clock = c.Now()
	for _, m := range a.msgs {
		c.Toast(m)
	}
	a.msgs = nil

	// Debounce cross-recording search slightly while typing.
	trimmed := strings.TrimSpace(a.searchQuery)
	if trimmed != a.lastSearched {
		if wait := 180*time.Millisecond - a.clock.Sub(a.searchAt); wait > 0 {
			c.After(wait)
		} else {
			a.runSearch(trimmed)
		}
	}
}

func (a *App) windowShortcuts(c *ui.Context) {
	c.OnWindowShortcut(ui.Cmd, ui.KeyZ, a.undo)
	c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyZ, a.redo)
	c.OnWindowShortcut(ui.Cmd, ui.KeyF, func() { a.searchH.Focus(c) })
	c.OnWindowShortcut(ui.Cmd, ui.KeyO, a.triggerImportFiles)
	c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyO, a.triggerImportFolder)
	c.OnWindowShortcut(ui.Cmd, ui.KeyE, a.openExportModal)
	c.OnWindowShortcut(ui.Cmd, ui.KeyP, func() { a.player.PlayPause() })
	c.OnWindowShortcut(ui.Cmd, ui.KeyBracketLeft, func() { a.player.SeekDelta(-5000) })
	c.OnWindowShortcut(ui.Cmd, ui.KeyBracketRight, func() { a.player.SeekDelta(5000) })
}

func accent(c *ui.Context) ui.Color {
	t := c.Theme()
	if !c.WindowActive() {
		return t.InactiveAccent
	}
	return t.Accent
}

// ---- Theme-aware semantic colors ----

func softAccentBg(t *ui.Theme) ui.Color {
	if t.Dark {
		return ui.RGBA(59, 130, 246, 0.22)
	}
	return ui.RGBA(37, 99, 235, 0.11)
}

func softGreenBg(t *ui.Theme) ui.Color {
	if t.Dark {
		return ui.RGBA(34, 197, 94, 0.18)
	}
	return ui.RGBA(22, 163, 74, 0.12)
}

func greenText(t *ui.Theme) ui.Color {
	if t.Dark {
		return ui.Hex("#4ADE80")
	}
	return ui.Hex("#15803D")
}

func softAmberBg(t *ui.Theme) ui.Color {
	if t.Dark {
		return ui.RGBA(245, 158, 11, 0.11)
	}
	return ui.RGBA(217, 119, 6, 0.09)
}

func amberText(t *ui.Theme) ui.Color {
	if t.Dark {
		return ui.Hex("#FBBF24")
	}
	return ui.Hex("#B45309")
}

func softRedBg(t *ui.Theme) ui.Color {
	if t.Dark {
		return ui.RGBA(239, 68, 68, 0.22)
	}
	return ui.RGBA(220, 38, 38, 0.11)
}

func redText(t *ui.Theme) ui.Color {
	if t.Dark {
		return ui.Hex("#F87171")
	}
	return ui.Hex("#B91C1C")
}

func softNeutralBg(t *ui.Theme) ui.Color {
	if t.Dark {
		return ui.RGBA(255, 255, 255, 0.08)
	}
	return ui.RGBA(0, 0, 0, 0.06)
}

func statusColors(t *ui.Theme, st model.RecordingStatus) (ui.Color, ui.Color) {
	switch st {
	case model.StatusReviewed:
		return softGreenBg(t), greenText(t)
	case model.StatusReady:
		return softAccentBg(t), t.Accent
	case model.StatusTranscribing, model.StatusQueued, model.StatusImporting:
		return softAmberBg(t), amberText(t)
	case model.StatusFailed:
		return softRedBg(t), redText(t)
	default:
		return softNeutralBg(t), t.TextMuted
	}
}

// ---- Left Sidebar (Projects + Recordings + Model Readiness) ----

func (a *App) sidebarColumn(c *ui.Context, vibrant bool) {
	t := c.Theme()
	side := ui.Column(c.Key("sidebar")).Width(sidebarW).Shrink(0).
		BorderEndWidth(1).BorderColor(t.Border)
	if !vibrant {
		side.Background(t.Surface)
	}
	side.Children(func() {
		// Drag region aligned with macOS traffic lights
		ui.Box(c).Height(titleBarH).Shrink(0).DragWindow()

		// Projects section header + compact chips
		ui.Column(c).Padding(4, 12, 10, 12).Gap(8).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Children(func() {
				ui.Text(c, sProjects).FontSize(11).Bold().TextColor(t.TextMuted).Grow(1)
				btn := ui.ButtonBase(c.Key("add-proj-btn")).Padding(2, 6).Radius(5).Gap(3).AlignItems(ui.Center)
				if btn.Hovered() {
					btn.Background(softNeutralBg(t))
				}
				if btn.Clicked() {
					a.newProjM = textModalState{open: true}
				}
				btn.Children(func() {
					ui.Icon(c, iconPlus).Size(12, 12).TextColor(t.TextMuted)
					ui.Text(c, sNewProjectBtn).FontSize(11).TextColor(t.TextMuted)
				})
			})

			// Project list items
			ui.Column(c).Gap(2).Children(func() {
				totalCount := 0
				for _, p := range a.projects {
					totalCount += p.RecordingCount
				}
				a.projectRow(c, "", sAllRecordings, totalCount)
				for _, p := range a.projects {
					a.projectRow(c, p.ID, p.Name, p.RecordingCount)
				}
			})
		})

		ui.Divider(c)

		// Recording list header
		ui.Row(c).Padding(10, 12, 6, 12).AlignItems(ui.Center).Children(func() {
			ui.Text(c, sRecordings).FontSize(11).Bold().TextColor(t.TextMuted).Grow(1)
			ui.Text(c, fmt.Sprintf("%d 条", len(a.recordings))).FontSize(11).TextColor(t.TextMuted)
		})

		// Scrollable recording cards
		ui.Scroll(c.Key("rec-list-scroll")).Grow(1).Padding(0, 8, 8, 8).Children(func() {
			if len(a.recordings) == 0 {
				ui.Column(c).Padding(24, 12).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Icon(c, iconWave).Size(24, 24).TextColor(t.TextMuted)
					ui.Text(c, sNoRecordings).FontSize(13).TextColor(t.TextMuted)
					ui.Text(c, sDropHintShort).FontSize(11).TextColor(t.TextMuted)
				})
				return
			}
			ui.Column(c).Gap(4).Children(func() {
				for _, r := range a.recordings {
					a.recordingCard(c, r)
				}
			})
		})

		// Sidebar footer: model readiness button
		ui.Divider(c)
		installed := a.installedModelCount()
		total := len(a.models)
		foot := ui.ButtonBase(c.Key("sidebar-models-btn")).Padding(10, 12).Gap(8).AlignItems(ui.Center)
		if foot.Hovered() {
			foot.Background(softNeutralBg(t))
		}
		if foot.Clicked() {
			a.modelsM.open = true
			a.later(a.reloadModelsAndEnv)
		}
		foot.Children(func() {
			dotColor := greenText(t)
			lbl := fmt.Sprintf(sModelReadyFmt, installed, total)
			if installed == 0 {
				dotColor = amberText(t)
				lbl = sModelNoneReady
			}
			ui.Box(c).Size(7, 7).Radius(4).Background(dotColor).Shrink(0)
			ui.Text(c, lbl).FontSize(12).TextColor(t.Text).SingleLine().Grow(1)
			ui.Icon(c, iconChip).Size(14, 14).TextColor(t.TextMuted)
		})
	})
}

func (a *App) projectRow(c *ui.Context, id, name string, count int) {
	t := c.Theme()
	selected := a.selectedProject == id
	row := ui.ButtonBase(c.Key("proj-"+id)).Height(28).Padding(0, 8).Radius(6).Gap(6).AlignItems(ui.Center)
	if selected {
		row.Background(softAccentBg(t))
	} else if row.Hovered() {
		row.Background(softNeutralBg(t))
	}
	if row.Clicked() {
		pid := id
		a.later(func() {
			if a.selectedProject != pid {
				a.selectedProject = pid
				a.reloadRecordings(true)
			}
		})
	}
	row.Children(func() {
		fg := t.Text
		if selected {
			fg = accent(c)
		}
		ui.Icon(c, iconFolder).Size(13, 13).TextColor(fg)
		txt := ui.Text(c, name).FontSize(12).TextColor(fg).SingleLine().Grow(1).MinWidth(0)
		if selected {
			txt.Bold()
		}
		ui.Text(c, fmt.Sprintf("%d", count)).FontSize(11).TextColor(t.TextMuted)
	})
}

func (a *App) recordingCard(c *ui.Context, r model.RecordingSummary) {
	t := c.Theme()
	selected := r.ID == a.selectedRecID
	card := ui.ButtonBase(c.Key("rec-"+r.ID)).Padding(9, 10).Radius(8).Gap(5)
	if selected {
		card.Background(softAccentBg(t)).Border(1, ui.RGBA(accent(c).R, accent(c).G, accent(c).B, 0.38))
	} else if card.Hovered() {
		card.Background(softNeutralBg(t)).Border(1, ui.Transparent)
	} else {
		card.Border(1, ui.Transparent)
	}
	if card.Clicked() {
		id := r.ID
		a.later(func() { a.selectRecording(id) })
	}
	card.ContextMenu(func(m *ui.Menu) {
		if m.Item(sCtxTranscribe).Chosen() {
			id := r.ID
			a.later(func() { a.startTranscribe(id, a.selectedModelID) })
		}
		if m.Item(sCtxRename).Chosen() {
			id, title := r.ID, r.Title
			a.later(func() {
				a.renameM = textModalState{open: true, targetID: id, value: title}
			})
		}
		m.Separator()
		if m.Item(sCtxDelete).Chosen() {
			id := r.ID
			a.later(func() { a.deleteRecording(id) })
		}
	})
	card.Children(func() {
		ui.Column(c).Fill().Gap(5).Children(func() {
			titleEl := ui.Text(c, r.Title).FontSize(13).SingleLine().TextColor(t.Text)
			if selected {
				titleEl.Bold()
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				bg, fg := statusColors(t, r.Status)
				pillTag(c, statusLabel(r.Status, r.Progress), bg, fg)
				if r.DurationMs > 0 {
					ui.Text(c, formatMMSS(r.DurationMs)).FontSize(11).TextColor(t.TextMuted)
				}
				ui.Spacer(c)
				if r.TranscriptCount > 1 {
					ui.Text(c, fmt.Sprintf("%d版本", r.TranscriptCount)).FontSize(10).TextColor(t.TextMuted)
				}
			})
			if r.ActiveModelName != "" {
				ui.Text(c, r.ActiveModelName).FontSize(11).TextColor(t.TextMuted).SingleLine()
			}
		})
	})
}

// ---- Main Column (Toolbar + Audio Player + Proofreading Workspace + Footer) ----

func (a *App) mainColumn(c *ui.Context) {
	t := c.Theme()
	ui.Column(c.Key("main-col")).Grow(1).MinWidth(0).Background(t.Background).Children(func() {
		a.toolbar(c)
		ui.Divider(c)
		if a.searchOpen && strings.TrimSpace(a.searchQuery) != "" {
			a.searchResultsStrip(c)
		}
		if a.detail == nil {
			a.welcomeEmptyState(c)
		} else {
			a.workspaceBody(c)
		}
		a.footerBar(c)
	})
}

func (a *App) toolbar(c *ui.Context) {
	t := c.Theme()
	ui.Toolbar(c, func() {
		// Left: Import actions
		if ui.Button(c.Key("tb-import-files"), sImportFilesBtn).Height(28).Padding(0, 10).FontSize(12).Clicked() {
			a.later(a.triggerImportFiles)
		}
		if ui.Button(c.Key("tb-import-folder"), sImportFolderBtn).Height(28).Padding(0, 10).FontSize(12).Clicked() {
			a.later(a.triggerImportFolder)
		}

		ui.Spacer(c)

		// Search field
		sf := ui.SearchField(c.Key("tb-search"), &a.searchQuery).
			Bind(&a.searchH).
			Placeholder(sSearchPlaceholder).
			Width(210).Height(28)
		if sf.Changed() {
			a.searchAt = a.clock
		}

		// Model selector
		if len(a.models) > 0 {
			opts := make([]string, len(a.models))
			for i, m := range a.models {
				opts[i] = a.modelSelectLabel(m)
			}
			cur := a.selectedModelLabel()
			if cur == "" {
				cur = opts[0]
			}
			if ui.Select(c.Key("tb-model-select"), &cur, opts).Width(188).Height(28).Changed() {
				chosen := cur
				a.later(func() { a.selectModelByLabel(chosen) })
			}
		}

		// Transcribe CTA
		ctaLabel := sStartTranscribe
		if a.detail != nil && len(a.detail.Transcripts) > 0 {
			ctaLabel = sRetranscribe
		}
		canRun := a.detail != nil && a.detail.Recording.Status != model.StatusImporting
		if ui.PrimaryButton(c.Key("tb-transcribe"), ctaLabel).Height(28).Padding(0, 12).FontSize(12).Disabled(!canRun).Clicked() {
			id := a.selectedRecID
			mid := a.selectedModelID
			a.later(func() { a.startTranscribe(id, mid) })
		}

		// Export & Models buttons
		hasTr := a.detail != nil && a.detail.ActiveTranscript != nil
		if ui.Button(c.Key("tb-export"), sExportBtn).Height(28).Padding(0, 10).FontSize(12).Disabled(!hasTr).Clicked() {
			a.later(a.openExportModal)
		}
		modBtn := ui.Button(c.Key("tb-models"), sModelsBtn).Height(28).Padding(0, 10).FontSize(12)
		if a.installedModelCount() == 0 {
			modBtn.TextColor(amberText(t))
		}
		if modBtn.Clicked() {
			a.modelsM.open = true
			a.later(a.reloadModelsAndEnv)
		}
	})
}

func (a *App) searchResultsStrip(c *ui.Context) {
	t := c.Theme()
	ui.Column(c.Key("search-results")).Padding(10, 20).Background(t.Surface).Gap(6).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf("%s（%d 处匹配）", sSearchResults, len(a.searchHits))).
				FontSize(12).Bold().TextColor(t.Text).Grow(1)
			if ui.Button(c.Key("search-clear"), sClearSearch).Height(22).Padding(0, 8).FontSize(11).Clicked() {
				a.searchQuery = ""
				a.lastSearched = ""
				a.searchHits = nil
				a.searchOpen = false
			}
		})
		if len(a.searchHits) == 0 {
			ui.Text(c, sSearchEmpty).FontSize(12).TextColor(t.TextMuted)
			return
		}
		maxShow := len(a.searchHits)
		if maxShow > 6 {
			maxShow = 6
		}
		ui.Column(c).Gap(4).Children(func() {
			for i := 0; i < maxShow; i++ {
				h := a.searchHits[i]
				row := ui.ButtonBase(c.Key("hit-"+h.SegmentID)).Padding(5, 8).Radius(6).Gap(8).AlignItems(ui.Center)
				if row.Hovered() {
					row.Background(softAccentBg(t))
				}
				if row.Clicked() {
					hit := h
					a.later(func() { a.jumpToHit(hit) })
				}
				row.Children(func() {
					pillTag(c, formatMMSS(h.StartMs), softAccentBg(t), accent(c))
					ui.Text(c, h.RecordingTitle).FontSize(12).Bold().TextColor(t.Text).SingleLine().MaxWidth(180)
					ui.Text(c, h.Text).FontSize(12).TextColor(t.TextMuted).SingleLine().Grow(1).MinWidth(0)
				})
			}
		})
	})
}

func (a *App) welcomeEmptyState(c *ui.Context) {
	t := c.Theme()
	ui.Column(c.Key("welcome")).Grow(1).Justify(ui.Center).AlignItems(ui.Center).Padding(32).Gap(14).Children(func() {
		ui.Box(c).Size(56, 56).Radius(16).Background(softAccentBg(t)).
			Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconWave).Size(28, 28).TextColor(accent(c))
		})
		ui.Text(c, sWelcomeTitle).FontSize(20).Bold()
		ui.Text(c, sWelcomeSubtitle).FontSize(13).TextColor(t.TextMuted)
		ui.Text(c, sWelcomeSupport).FontSize(12).TextColor(t.TextMuted)
		ui.Row(c).Gap(10).Margin(8, 0, 0, 0).Children(func() {
			if ui.PrimaryButton(c.Key("wel-import"), sImportFilesBtn).Height(34).Padding(0, 16).Clicked() {
				a.later(a.triggerImportFiles)
			}
			if ui.Button(c.Key("wel-folder"), sImportFolderBtn).Height(34).Padding(0, 14).Clicked() {
				a.later(a.triggerImportFolder)
			}
			if ui.Button(c.Key("wel-models"), sOpenModelsBtn).Height(34).Padding(0, 14).Clicked() {
				a.modelsM.open = true
				a.later(a.reloadModelsAndEnv)
			}
		})
	})
}

func (a *App) workspaceBody(c *ui.Context) {
	t := c.Theme()
	rec := a.detail.Recording
	posMs, durMs, playing := a.player.Snapshot()
	if durMs == 0 {
		durMs = rec.DurationMs
	}
	activeSeg := a.currentPlayingSegment(posMs)

	ui.Column(c.Key("workspace")).Grow(1).MinWidth(0).Padding(16, 24, 0, 24).Gap(14).Children(func() {
		// 1. Recording title + reviewed toggle + research note
		ui.Column(c).Gap(6).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Text(c, rec.Title).FontSize(18).Bold().SingleLine().Grow(1).MinWidth(0)
				if ui.Button(c.Key("rec-rename-btn"), "重命名").Height(26).Padding(0, 9).FontSize(12).Clicked() {
					a.renameM = textModalState{open: true, targetID: rec.ID, value: rec.Title}
				}
				if rec.Status == model.StatusReady || rec.Status == model.StatusReviewed {
					revLabel := sMarkReviewBtn
					if rec.Status == model.StatusReviewed {
						revLabel = "✓ " + sReviewedDone
					}
					revBtn := ui.Button(c.Key("rec-review-btn"), revLabel).Height(26).Padding(0, 10).FontSize(12)
					if rec.Status == model.StatusReviewed {
						revBtn.Background(softGreenBg(t)).TextColor(greenText(t))
					}
					if revBtn.Clicked() {
						rCopy := rec
						a.later(func() { a.toggleReviewed(rCopy) })
					}
				}
			})

			// Compact research note line
			noteIn := ui.TextInput(c.Key("rec-note-"+rec.ID), &a.noteDraft).
				Placeholder(sNotePlaceholder).Height(28).FontSize(12)
			if noteIn.Submitted() || (!noteIn.Focused() && a.noteDraft != rec.Note) {
				a.later(a.saveRecordingNote)
			}
		})

		// 2. Sticky Audio Deck + Interactive Waveform Scrubber
		a.audioDeck(c, rec, posMs, durMs, playing, activeSeg)

		// 3. Active Job Banner (if importing / queued / transcribing)
		if job := a.activeJobForRecording(rec.ID); job != nil {
			a.recordingJobBanner(c, *job)
		}

		// 4. Transcript area (version switcher + filter + scrollable proofreading stream)
		a.transcriptArea(c, rec, posMs, playing, activeSeg)
	})
}

func (a *App) audioDeck(c *ui.Context, rec model.Recording, posMs, durMs int64, playing bool, activeSeg *model.Segment) {
	t := c.Theme()
	canPlay := rec.AudioPath != "" && rec.Status != model.StatusImporting

	ui.Column(c.Key("audio-deck")).Padding(12, 14).Radius(12).
		Background(t.Surface).Border(1, t.Border).Gap(10).Children(func() {
		// Top row: Transport + Interactive Waveform + Time Readout
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			// Play/Pause primary circle-ish button
			playBtn := ui.ButtonBase(c.Key("play-btn")).Size(36, 36).Radius(18).
				Justify(ui.Center).AlignItems(ui.Center).Disabled(!canPlay).Shrink(0)
			if canPlay {
				playBtn.Background(accent(c))
			} else {
				playBtn.Background(softNeutralBg(t))
			}
			if playBtn.Clicked() {
				a.later(func() { a.player.PlayPause() })
			}
			playBtn.Children(func() {
				ic := iconPlay
				if playing {
					ic = iconPause
				}
				fg := t.AccentText
				if !canPlay {
					fg = t.TextMuted
				}
				ui.Icon(c, ic).Size(15, 15).TextColor(fg)
			})

			// -5s / +5s jump buttons
			if ui.Button(c.Key("seek-back"), "-5s").Height(28).Padding(0, 8).FontSize(11).Disabled(!canPlay).Clicked() {
				a.later(func() { a.player.SeekDelta(-5000) })
			}
			if ui.Button(c.Key("seek-fwd"), "+5s").Height(28).Padding(0, 8).FontSize(11).Disabled(!canPlay).Clicked() {
				a.later(func() { a.player.SeekDelta(5000) })
			}

			// Interactive Waveform Scrubber
			a.waveformScrubber(c, rec.Waveform, posMs, durMs, activeSeg, canPlay)

			// Time display
			ui.Text(c, fmt.Sprintf("%s / %s", formatMMSS(posMs), formatMMSS(durMs))).
				FontSize(12).TextColor(t.TextMuted).SingleLine().Shrink(0)
		})

		// Bottom row: Pitch-preserving Speed pills + Loop + Follow
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, sSpeedLabel).FontSize(11).TextColor(t.TextMuted)
			curSpdIdx := speedIndex(a.player.Speed())
			for i, spd := range playbackSpeeds {
				sVal := spd
				active := i == curSpdIdx
				lbl := speedLabel(spd)
				btn := ui.ButtonBase(c.Key(fmt.Sprintf("spd-%d", i))).Height(22).Padding(0, 8).Radius(6).
					Justify(ui.Center).AlignItems(ui.Center)
				if active {
					btn.Background(softAccentBg(t))
				} else if btn.Hovered() {
					btn.Background(softNeutralBg(t))
				}
				if btn.Clicked() {
					a.later(func() { a.player.SetSpeed(sVal) })
				}
				btn.Children(func() {
					fg := t.TextMuted
					if active {
						fg = accent(c)
					}
					el := ui.Text(c, lbl).FontSize(11).TextColor(fg)
					if active {
						el.Bold()
					}
				})
			}

			ui.Spacer(c)

			// Loop current segment pill
			loopOn := a.player.Looping()
			loopBtn := ui.ButtonBase(c.Key("loop-btn")).Height(24).Padding(0, 9).Radius(6).Gap(4).AlignItems(ui.Center)
			if loopOn {
				loopBtn.Background(softAccentBg(t))
			} else if loopBtn.Hovered() {
				loopBtn.Background(softNeutralBg(t))
			}
			if loopBtn.Clicked() {
				a.later(a.toggleSegmentLoop)
			}
			loopBtn.Children(func() {
				fg := t.TextMuted
				if loopOn {
					fg = accent(c)
				}
				ui.Icon(c, iconLoop).Size(12, 12).TextColor(fg)
				ui.Text(c, sLoopLabel).FontSize(11).TextColor(fg)
			})

			// Follow playback toggle
			folBtn := ui.ButtonBase(c.Key("follow-btn")).Height(24).Padding(0, 9).Radius(6).Gap(4).AlignItems(ui.Center)
			if a.followPlay {
				folBtn.Background(softAccentBg(t))
			} else if folBtn.Hovered() {
				folBtn.Background(softNeutralBg(t))
			}
			if folBtn.Clicked() {
				a.followPlay = !a.followPlay
			}
			folBtn.Children(func() {
				fg := t.TextMuted
				if a.followPlay {
					fg = accent(c)
				}
				ui.Text(c, sFollowLabel).FontSize(11).TextColor(fg)
			})
		})
	})
}

func (a *App) waveformScrubber(c *ui.Context, peaks []float32, posMs, durMs int64, activeSeg *model.Segment, enabled bool) {
	t := c.Theme()
	ac := accent(c)
	mutedBar := ui.RGBA(120, 125, 135, 0.34)
	if t.Dark {
		mutedBar = ui.RGBA(200, 205, 215, 0.24)
	}
	segHighlight := ui.RGBA(ac.R, ac.G, ac.B, 0.12)

	wave := ui.Box(c.Key("waveform")).Bind(&a.waveH).Grow(1).MinWidth(140).Height(42).Radius(8)
	if enabled && (wave.Pressed() || wave.Clicked()) {
		if px, _, ok := wave.PointerPosition(); ok {
			b := a.waveH.Bounds(c)
			if b.W > 1 && durMs > 0 {
				frac := float64(px / b.W)
				if frac < 0 {
					frac = 0
				}
				if frac > 1 {
					frac = 1
				}
				target := int64(frac * float64(durMs))
				a.later(func() { a.player.SeekMs(target, false) })
			}
		}
	}

	wave.Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 4 || r.H <= 4 {
			return
		}
		var progress float32
		if durMs > 0 {
			progress = float32(posMs) / float32(durMs)
			if progress < 0 {
				progress = 0
			}
			if progress > 1 {
				progress = 1
			}
		}

		// Subtle highlight under the currently playing segment span
		if activeSeg != nil && durMs > 0 {
			s0 := float32(activeSeg.StartMs) / float32(durMs)
			s1 := float32(activeSeg.EndMs) / float32(durMs)
			if s1 > s0 {
				segRect := ui.Rect{
					X: r.X + s0*r.W,
					Y: r.Y + 2,
					W: (s1 - s0) * r.W,
					H: r.H - 4,
				}
				p.Fill(segRect, segHighlight, 4)
			}
		}

		// Waveform bars
		const barW = float32(2.5)
		const step = float32(4.5)
		count := int(r.W / step)
		if count < 12 {
			count = 12
		}
		midY := r.Y + r.H/2
		maxHalfH := (r.H - 8) / 2
		playX := r.X + progress*r.W

		for i := 0; i < count; i++ {
			x := r.X + float32(i)*step + 1
			if x+barW > r.X+r.W {
				break
			}
			amp := float32(0.18)
			if len(peaks) > 0 {
				idx := i * len(peaks) / count
				if idx >= len(peaks) {
					idx = len(peaks) - 1
				}
				amp = peaks[idx]
				if amp < 0.10 {
					amp = 0.10
				}
			}
			halfH := amp * maxHalfH
			barColor := mutedBar
			if x <= playX {
				barColor = ac
			}
			p.Fill(ui.Rect{X: x, Y: midY - halfH, W: barW, H: halfH * 2}, barColor, 1.2)
		}

		// Playhead needle
		p.Fill(ui.Rect{X: playX - 1, Y: r.Y + 2, W: 2, H: r.H - 4}, ac, 1)
	})
}

func (a *App) recordingJobBanner(c *ui.Context, job model.Job) {
	t := c.Theme()
	ui.Column(c.Key("job-banner-"+job.ID)).Padding(10, 14).Radius(10).
		Background(softAmberBg(t)).Border(1, ui.RGBA(217, 119, 6, 0.28)).Gap(6).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			stage := job.Stage
			if stage == "" {
				if job.State == model.JobQueued {
					stage = sQueuedLabel
				} else {
					stage = sTranscribingLabel
				}
			}
			ui.Text(c, fmt.Sprintf("%s · %d%%", stage, job.Progress)).FontSize(12).Bold().TextColor(amberText(t)).Grow(1)
			if ui.Button(c.Key("job-cancel-"+job.ID), sCancelBtn).Height(24).Padding(0, 10).FontSize(11).Clicked() {
				jid := job.ID
				a.later(func() { a.cancelJob(jid) })
			}
		})
		ui.Progress(c.Key("job-prog-"+job.ID), float64(job.Progress)/100.0).Height(5)
	})
}

func (a *App) transcriptArea(c *ui.Context, rec model.Recording, posMs int64, playing bool, activeSeg *model.Segment) {
	t := c.Theme()

	// Importing state
	if rec.Status == model.StatusImporting {
		ui.Column(c).Grow(1).Justify(ui.Center).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Spinner(c).Size(24, 24)
			ui.Text(c, sImportingTitle).FontSize(15).Bold()
			ui.Text(c, sImportingDesc).FontSize(12).TextColor(t.TextMuted)
		})
		return
	}

	// Failed without any transcript
	if rec.Status == model.StatusFailed && a.detail.ActiveTranscript == nil {
		ui.Column(c).Grow(1).Justify(ui.Center).AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Text(c, sFailedTitle).FontSize(16).Bold().TextColor(redText(t))
			if rec.LastError != "" {
				ui.Text(c, rec.LastError).FontSize(12).TextColor(t.TextMuted)
			}
			if ui.PrimaryButton(c.Key("retry-tr"), sStartTranscribe).Height(32).Padding(0, 16).Clicked() {
				id, mid := rec.ID, a.selectedModelID
				a.later(func() { a.startTranscribe(id, mid) })
			}
		})
		return
	}

	// Untranscribed empty callout
	if a.detail.ActiveTranscript == nil {
		ui.Column(c.Key("untranscribed")).Grow(1).Justify(ui.Center).AlignItems(ui.Center).Padding(24).Gap(12).Children(func() {
			ui.Icon(c, iconSparkle).Size(28, 28).TextColor(accent(c))
			ui.Text(c, sUntranscribedHead).FontSize(15).Bold()
			ui.Text(c, sUntranscribedSub).FontSize(12).TextColor(t.TextMuted)
			if !a.isModelInstalled(a.selectedModelID) {
				ui.Text(c, sNeedModelFirst).FontSize(12).TextColor(amberText(t))
				if ui.PrimaryButton(c.Key("open-models-cta"), sOpenModelsBtn).Height(34).Padding(0, 16).Clicked() {
					a.modelsM.open = true
					a.later(a.reloadModelsAndEnv)
				}
			} else {
				if ui.PrimaryButton(c.Key("start-tr-cta"), sStartTranscribe).Height(34).Padding(0, 18).Clicked() {
					id, mid := rec.ID, a.selectedModelID
					a.later(func() { a.startTranscribe(id, mid) })
				}
			}
		})
		return
	}

	// Version switcher + segment filter bar
	total, _, edited, highlighted := a.segmentStats()
	ui.Row(c.Key("ver-strip")).AlignItems(ui.Center).Gap(8).Children(func() {
		// Version pills
		ui.Row(c).Gap(6).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
			for _, tr := range a.detail.Transcripts {
				tr := tr
				isActive := tr.ID == a.detail.ActiveTranscript.Summary.ID
				pill := ui.ButtonBase(c.Key("ver-"+tr.ID)).Height(26).Padding(0, 10).Radius(7).Gap(5).AlignItems(ui.Center)
				if isActive {
					pill.Background(softAccentBg(t)).Border(1, ui.RGBA(accent(c).R, accent(c).G, accent(c).B, 0.35))
				} else if pill.Hovered() {
					pill.Background(softNeutralBg(t)).Border(1, t.Border)
				} else {
					pill.Background(t.Surface).Border(1, t.Border)
				}
				if pill.Clicked() && !isActive {
					rid, tid := rec.ID, tr.ID
					a.later(func() { a.switchTranscript(rid, tid) })
				}
				pill.ContextMenu(func(m *ui.Menu) {
					if m.Item(sDeleteVersion).Chosen() {
						tid := tr.ID
						a.later(func() { a.deleteTranscript(tid) })
					}
				})
				pill.Children(func() {
					fg := t.TextMuted
					if isActive {
						fg = accent(c)
					}
					meta := fmt.Sprintf("%s · %d段", tr.ModelName, tr.SegmentCount)
					if e := formatElapsed(tr.ElapsedMs); e != "" {
						meta += " · " + e
					}
					el := ui.Text(c, meta).FontSize(11).TextColor(fg).SingleLine()
					if isActive {
						el.Bold()
					}
				})
			}
		})

		// Filter segmented control
		filt := int(a.segFilter)
		lblAll := fmt.Sprintf("%s (%d)", sFilterAll, total)
		lblHL := fmt.Sprintf("%s (%d)", sFilterHighlighted, highlighted)
		lblEd := fmt.Sprintf("%s (%d)", sFilterEdited, edited)
		if ui.Segmented(c.Key("seg-filter"), &filt, lblAll, lblHL, lblEd).Changed() {
			a.segFilter = segFilter(filt)
		}
	})

	// Scrollable proofreading segments stream
	segs := a.filteredSegments()
	activeID := ""
	if activeSeg != nil {
		activeID = activeSeg.ID
	}

	ui.Scroll(c.Key("seg-scroll")).Grow(1).Padding(2, 2, 16, 2).Children(func() {
		if len(segs) == 0 {
			ui.Column(c).Padding(36, 16).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, sNoFilterMatches).FontSize(13).TextColor(t.TextMuted)
			})
			return
		}
		ui.Column(c).Gap(6).Children(func() {
			for _, seg := range segs {
				a.segmentRow(c, seg, seg.ID == activeID, playing)
			}
			ui.Text(c, sEditHint).FontSize(11).TextColor(t.TextMuted).Margin(8, 0, 0, 74)
		})
	})
}

func (a *App) segmentRow(c *ui.Context, seg model.Segment, isCurrent, playing bool) {
	t := c.Theme()
	isEditing := a.editingSegID == seg.ID

	rowBg := ui.Transparent
	borderCol := ui.Transparent
	if isEditing {
		rowBg = t.Surface
		borderCol = accent(c)
	} else if isCurrent {
		rowBg = softAccentBg(t)
		borderCol = ui.RGBA(accent(c).R, accent(c).G, accent(c).B, 0.28)
	} else if seg.Highlighted {
		rowBg = softAmberBg(t)
		borderCol = ui.RGBA(217, 119, 6, 0.22)
	}

	card := ui.Row(c.Key("seg-"+seg.ID)).Padding(10, 12).Radius(10).Gap(12).
		Background(rowBg).Border(1, borderCol).AlignItems(ui.Start)

	card.Children(func() {
		// Left rail: clickable timestamp pill
		tsBtn := ui.ButtonBase(c.Key("ts-"+seg.ID)).Width(60).Height(24).Radius(6).
			Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Margin(2, 0, 0, 0)
		if isCurrent {
			tsBtn.Background(accent(c))
		} else if tsBtn.Hovered() {
			tsBtn.Background(softAccentBg(t))
		} else {
			tsBtn.Background(softNeutralBg(t))
		}
		if tsBtn.Clicked() {
			ms := seg.StartMs
			a.later(func() {
				if a.player.Looping() {
					a.player.SetLoop(true, seg.StartMs, seg.EndMs)
				}
				a.player.SeekMs(ms, true)
			})
		}
		tsBtn.Children(func() {
			fg := t.TextMuted
			if isCurrent {
				fg = t.AccentText
			}
			ui.Text(c, formatMMSS(seg.StartMs)).FontSize(11).Bold().TextColor(fg).SingleLine()
		})

		// Center column: editable text or reading text + badges + note
		ui.Column(c).Grow(1).MinWidth(0).Gap(6).Children(func() {
			if isEditing {
				ta := ui.TextArea(c.Key("edit-ta-"+seg.ID), &a.editDraft).Lines(2, 6).FontSize(14)
				if a.editJustOpen {
					ta.AutoFocus()
					a.editJustOpen = false
				}
				ta.OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEnter && (k.Mods&ui.Cmd) != 0 {
						a.editDraft = k.Text()
						a.later(a.commitEditSegment)
						return true
					}
					if k.Key == ui.KeyEscape {
						a.later(a.cancelEditSegment)
						return true
					}
					return false
				})
				ui.TextInput(c.Key("edit-note-"+seg.ID), &a.editNote).
					Placeholder(sSegNotePlace).Height(26).FontSize(12)
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if seg.IsEdited() {
						if ui.Button(c.Key("edit-rev-"+seg.ID), sRevertOriginal).Height(24).Padding(0, 8).FontSize(11).Clicked() {
							id := seg.ID
							a.editingSegID = ""
							a.later(func() { a.revertSegment(id) })
						}
					}
					ui.Spacer(c)
					if ui.Button(c.Key("edit-cancel-"+seg.ID), sCancelBtn).Height(24).Padding(0, 10).FontSize(11).Clicked() {
						a.later(a.cancelEditSegment)
					}
					if ui.PrimaryButton(c.Key("edit-save-"+seg.ID), sSaveBtn).Height(24).Padding(0, 12).FontSize(11).Clicked() {
						a.later(a.commitEditSegment)
					}
				})
			} else {
				// Clickable reading block -> enters inline edit mode (left-aligned!)
				textBtn := ui.ButtonBase(c.Key("txt-"+seg.ID)).
					Justify(ui.Start).AlignItems(ui.Start).Padding(1, 2).Radius(4)
				if textBtn.Hovered() {
					textBtn.Background(softNeutralBg(t))
				}
				if textBtn.Clicked() {
					sCopy := seg
					a.later(func() { a.beginEditSegment(sCopy) })
				}
				textBtn.Children(func() {
					ui.Text(c, seg.EffectiveText()).FontSize(14).TextColor(t.Text).Grow(1).MinWidth(0)
				})

				// Metadata / note line when edited or annotated
				if seg.IsEdited() || seg.Note != "" {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						if seg.IsEdited() {
							pillTag(c, sEditedBadge, softNeutralBg(t), t.TextMuted)
							revLink := ui.ButtonBase(c.Key("rev-"+seg.ID)).Padding(1, 4).Radius(4)
							if revLink.Hovered() {
								revLink.Background(softNeutralBg(t))
							}
							if revLink.Clicked() {
								id := seg.ID
								a.later(func() { a.revertSegment(id) })
							}
							revLink.Children(func() {
								ui.Text(c, sRevertOriginal).FontSize(11).TextColor(accent(c))
							})
						}
						if seg.Note != "" {
							ui.Text(c, "批注："+seg.Note).FontSize(11).TextColor(amberText(t)).SingleLine().Grow(1).MinWidth(0)
						}
					})
				}
			}
		})

		// Right action strip: Highlight star + Edit button
		ui.Row(c).Gap(4).Shrink(0).AlignItems(ui.Center).Children(func() {
			starBtn := ui.ButtonBase(c.Key("star-"+seg.ID)).Size(26, 26).Radius(6).
				Justify(ui.Center).AlignItems(ui.Center)
			if starBtn.Hovered() {
				starBtn.Background(softNeutralBg(t))
			}
			if starBtn.Clicked() {
				sCopy := seg
				a.later(func() { a.toggleHighlight(sCopy) })
			}
			starBtn.Children(func() {
				if seg.Highlighted {
					ui.Icon(c, iconStarFilled).Size(14, 14).TextColor(amberText(t))
				} else {
					ui.Icon(c, iconStar).Size(14, 14).TextColor(t.TextMuted)
				}
			})

			if !isEditing {
				editBtn := ui.ButtonBase(c.Key("ed-"+seg.ID)).Size(26, 26).Radius(6).
					Justify(ui.Center).AlignItems(ui.Center)
				if editBtn.Hovered() {
					editBtn.Background(softNeutralBg(t))
				}
				if editBtn.Clicked() {
					sCopy := seg
					a.later(func() { a.beginEditSegment(sCopy) })
				}
				editBtn.Children(func() {
					ui.Icon(c, iconEdit).Size(13, 13).TextColor(t.TextMuted)
				})
			}
		})
	})
}

// ---- Footer Bar ----

func (a *App) footerBar(c *ui.Context) {
	t := c.Theme()
	ui.Divider(c)
	ui.Row(c.Key("footer")).Height(30).Padding(0, 16).Background(t.Surface).
		AlignItems(ui.Center).Gap(12).Shrink(0).Children(func() {
		total, chars, edited, highlighted := a.segmentStats()
		if a.detail != nil && a.detail.ActiveTranscript != nil {
			ui.Text(c, fmt.Sprintf("共 %d 段 · %d 字 · %d 处修订 · %d 处重点", total, chars, edited, highlighted)).
				FontSize(11).TextColor(t.TextMuted)
		} else {
			ui.Text(c, fmt.Sprintf("共 %d 条录音", len(a.recordings))).FontSize(11).TextColor(t.TextMuted)
		}

		// Quick Undo / Redo buttons
		if a.detail != nil {
			uBtn := ui.ButtonBase(c.Key("ft-undo")).Height(22).Padding(0, 6).Radius(4).Gap(3).AlignItems(ui.Center)
			if uBtn.Hovered() {
				uBtn.Background(softNeutralBg(t))
			}
			if uBtn.Clicked() {
				a.later(a.undo)
			}
			uBtn.Children(func() {
				ui.Icon(c, iconUndo).Size(11, 11).TextColor(t.TextMuted)
				ui.Text(c, mUndo).FontSize(11).TextColor(t.TextMuted)
			})

			rBtn := ui.ButtonBase(c.Key("ft-redo")).Height(22).Padding(0, 6).Radius(4).Gap(3).AlignItems(ui.Center)
			if rBtn.Hovered() {
				rBtn.Background(softNeutralBg(t))
			}
			if rBtn.Clicked() {
				a.later(a.redo)
			}
			rBtn.Children(func() {
				ui.Icon(c, iconRedo).Size(11, 11).TextColor(t.TextMuted)
				ui.Text(c, mRedo).FontSize(11).TextColor(t.TextMuted)
			})
		}

		ui.Spacer(c)

		// Active global job indicator
		if job := a.activeJob(); job != nil {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c).Size(12, 12)
				ui.Text(c, fmt.Sprintf("%s（%d%%）", job.Title, job.Progress)).FontSize(11).TextColor(accent(c)).SingleLine()
			})
		} else if a.env.Arch != "" {
			ui.Text(c, "纯本地离线处理 · "+a.env.Arch).FontSize(11).TextColor(t.TextMuted)
		}
	})
}
