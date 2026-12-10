package ui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

func (a *App) panels(c *ui.Context) {
	a.modelsModal(c)
	a.exportModal(c)
	a.newProjectModal(c)
	a.renameRecordingModal(c)
}

func (a *App) modelsModal(c *ui.Context) {
	t := c.Theme()
	ui.DialogBase(c.Key("models-modal"), &a.modelsM.open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.42))
		panel.Width(640).MaxHeight(680).Padding(20).Radius(14).
			Background(t.Background).Border(1, t.Border).Gap(14)

		// Header
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, sModelsTitle).FontSize(16).Bold()
				ui.Text(c, sModelsDesc).FontSize(12).TextColor(t.TextMuted)
			})
			if ui.Button(c.Key("models-close-top"), sCloseBtn).Clicked() {
				a.modelsM.open = false
			}
		})

		// Environment readiness strip
		ui.Column(c).Padding(10, 12).Radius(10).Background(t.Surface).Border(1, t.Border).Gap(6).Children(func() {
			ui.Text(c, sEnvSection).FontSize(11).Bold().TextColor(t.TextMuted)
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				archLabel := "架构：" + a.env.Arch
				if a.env.Arch == "arm64" {
					archLabel = "Apple Silicon (arm64)"
				} else if a.env.Arch == "amd64" {
					archLabel = "Intel Mac (amd64)"
				}
				statusChip(c, archLabel, true)
				ffmpegLbl := "ffmpeg 就绪"
				if !a.env.FFmpegAvailable {
					ffmpegLbl = "缺少 ffmpeg"
				}
				statusChip(c, ffmpegLbl, a.env.FFmpegAvailable)
				sherpaLbl := "sherpa-onnx 就绪"
				if a.env.SherpaVersion != "" {
					sherpaLbl = "sherpa-onnx " + a.env.SherpaVersion
				}
				if !a.env.SherpaAvailable {
					if a.env.UVAvailable {
						sherpaLbl = "首次转写将由 uv 自动安装 sherpa-onnx"
					} else {
						sherpaLbl = "缺少 uv / sherpa-onnx"
					}
				}
				statusChip(c, sherpaLbl, a.env.SherpaAvailable || a.env.UVAvailable)
			})
			if a.env.ModelsDir != "" {
				ui.Text(c, "权重目录："+a.env.ModelsDir).FontSize(11).TextColor(t.TextMuted).SingleLine()
			}
		})

		// Mirror acceleration selector
		ui.Column(c).Gap(6).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, sMirrorLabel).FontSize(12).Bold().Grow(1)
				if ui.Button(c.Key("mirror-direct"), sMirrorDirect).Height(24).Padding(0, 8).FontSize(11).Clicked() {
					a.modelsM.mirrorPrefix = ""
				}
				if ui.Button(c.Key("mirror-ghproxy"), sMirrorGhProxy).Height(24).Padding(0, 8).FontSize(11).Clicked() {
					a.modelsM.mirrorPrefix = "https://gh-proxy.com/"
				}
			})
			ui.TextInput(c.Key("mirror-input"), &a.modelsM.mirrorPrefix).Placeholder(sMirrorPlaceholder).Height(30)
		})

		// Model cards list
		ui.Scroll(c.Key("models-scroll")).Grow(1).MaxHeight(390).Children(func() {
			ui.Column(c).Gap(10).Children(func() {
				for _, m := range a.models {
					m := m
					dlJob := a.activeJobForModel(m.Spec.ID)
					ui.Column(c.Key("mcard-"+m.Spec.ID)).Padding(12, 14).Radius(10).
						Background(t.Surface).Border(1, t.Border).Gap(8).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Text(c, m.Spec.Name).FontSize(14).Bold()
							if m.Spec.Recommended {
								pillTag(c, sRecommendedBadge, t.Accent, t.AccentText)
							}
							if m.Spec.IntelReady {
								pillTag(c, sIntelReadyBadge, softNeutralBg(t), t.TextMuted)
							}
							ui.Spacer(c)
							if m.Installed {
								pillTag(c, sInstalledBadge, softGreenBg(t), greenText(t))
							} else if dlJob != nil {
								pillTag(c, fmt.Sprintf("下载中 %d%%", dlJob.Progress), softAccentBg(t), t.Accent)
							} else {
								pillTag(c, sNotInstalledBadge, softNeutralBg(t), t.TextMuted)
							}
						})
						ui.Text(c, m.Spec.Description).FontSize(12).TextColor(t.TextMuted)

						if dlJob != nil {
							ui.Column(c).Gap(4).Children(func() {
								ui.Progress(c.Key("dl-prog-"+m.Spec.ID), float64(dlJob.Progress)/100.0).Height(5)
								ui.Row(c).AlignItems(ui.Center).Children(func() {
									ui.Text(c, dlJob.Stage).FontSize(11).TextColor(t.TextMuted).Grow(1).SingleLine()
									if ui.Button(c.Key("dl-cancel-"+m.Spec.ID), sCancelBtn).Height(24).Padding(0, 10).FontSize(11).Clicked() {
										id := dlJob.ID
										a.later(func() { a.cancelJob(id) })
									}
								})
							})
						} else {
							ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
								sizeTxt := fmt.Sprintf("约 %d MB", m.Spec.SizeMB)
								if m.Installed && m.DiskBytes > 0 {
									sizeTxt = "已占用 " + formatBytes(m.DiskBytes)
								}
								ui.Text(c, sizeTxt+" · 引擎 "+m.Spec.Engine).FontSize(11).TextColor(t.TextMuted).Grow(1)
								if m.Installed {
									if a.selectedModelID != m.Spec.ID {
										if ui.Button(c.Key("use-m-"+m.Spec.ID), "设为当前模型").Height(26).Padding(0, 10).FontSize(12).Clicked() {
											id := m.Spec.ID
											a.later(func() { a.selectedModelID = id })
										}
									}
									if ui.Button(c.Key("del-m-"+m.Spec.ID), sDeleteModelBtn).Height(26).Padding(0, 10).FontSize(12).Clicked() {
										id := m.Spec.ID
										a.later(func() { a.deleteModel(id) })
									}
								} else {
									if ui.PrimaryButton(c.Key("dl-m-"+m.Spec.ID), sDownloadBtn).Height(26).Padding(0, 12).FontSize(12).Clicked() {
										id := m.Spec.ID
										a.later(func() { a.downloadModel(id) })
									}
								}
							})
						}
					})
				}
			})
		})
	})
}

func (a *App) exportModal(c *ui.Context) {
	t := c.Theme()
	ui.DialogBase(c.Key("export-modal"), &a.exportM.open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.42))
		panel.Width(640).MaxHeight(680).Padding(20).Radius(14).
			Background(t.Background).Border(1, t.Border).Gap(14)

		ui.Row(c).AlignItems(ui.Center).Children(func() {
			title := sExportTitle
			if a.detail != nil {
				title = sExportTitle + " · " + a.detail.Recording.Title
			}
			ui.Text(c, title).FontSize(15).Bold().SingleLine().Grow(1).MinWidth(0)
			if ui.Button(c.Key("exp-close-top"), sCloseBtn).Clicked() {
				a.exportM.open = false
			}
		})

		// Format selector + options
		ui.Column(c).Gap(10).Children(func() {
			labels := make([]string, len(exportFormats))
			for i, f := range exportFormats {
				labels[i] = exportFormatLabel(f)
			}
			curLabel := labels[0]
			if a.exportM.formatIdx >= 0 && a.exportM.formatIdx < len(labels) {
				curLabel = labels[a.exportM.formatIdx]
			}
			ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Text(c, sExportFormatLabel).FontSize(12).Bold()
				if ui.Select(c.Key("exp-fmt"), &curLabel, labels).Grow(1).Changed() {
					for i, l := range labels {
						if l == curLabel {
							a.exportM.formatIdx = i
							break
						}
					}
					a.later(a.refreshExportPreview)
				}
			})
			ui.Row(c).Gap(16).AlignItems(ui.Center).Children(func() {
				if ui.Checkbox(c.Key("exp-hl"), &a.exportM.hlOnly, sExportHighlight).Changed() {
					a.later(a.refreshExportPreview)
				}
				if ui.Checkbox(c.Key("exp-notes"), &a.exportM.notes, sExportNotes).Changed() {
					a.later(a.refreshExportPreview)
				}
			})
		})

		// Preview box
		ui.Column(c).Gap(6).Grow(1).Children(func() {
			ui.Text(c, sExportPreview).FontSize(12).Bold().TextColor(t.TextMuted)
			ui.Scroll(c.Key("exp-preview-scroll")).Height(260).Padding(12).Radius(8).
				Background(t.Surface).Border(1, t.Border).Children(func() {
				preview := a.exportM.preview
				if a.exportM.loading {
					preview = "正在生成预览…"
				} else if strings.TrimSpace(preview) == "" {
					preview = "（当前筛选条件下暂无可导出内容）"
				}
				ui.Text(c, preview).FontSize(12).TextColor(t.Text)
			})
		})

		// Action footer
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if ui.Button(c.Key("exp-batch"), sBatchExportBtn).Clicked() {
				a.later(a.exportProjectToDir)
			}
			ui.Spacer(c)
			if ui.Button(c.Key("exp-copy"), sCopyClipboardBtn).Clicked() {
				txt := a.exportM.preview
				c.WriteClipboard(txt)
				a.toast(sCopiedToast)
			}
			if ui.PrimaryButton(c.Key("exp-save"), sSaveFileBtn).Clicked() {
				a.later(a.exportCurrentToFile)
			}
		})
	})
}

func (a *App) newProjectModal(c *ui.Context) {
	ui.Modal(c.Key("new-proj-modal"), &a.newProjM.open, func() {
		ui.Text(c, sNewProjectTitle).FontSize(15).Bold()
		if ui.TextInput(c.Key("new-proj-input"), &a.newProjM.value).
			Placeholder(sNewProjectPlace).AutoFocus().Submitted() {
			name := a.newProjM.value
			a.newProjM.open = false
			a.newProjM.value = ""
			a.later(func() { a.createProject(name) })
		}
		ui.Row(c).Gap(8).Justify(ui.End).Margin(4, 0, 0, 0).Children(func() {
			if ui.Button(c.Key("new-proj-cancel"), sCancelBtn).Clicked() {
				a.newProjM.open = false
			}
			if ui.PrimaryButton(c.Key("new-proj-ok"), sCreateBtn).Clicked() {
				name := a.newProjM.value
				a.newProjM.open = false
				a.newProjM.value = ""
				a.later(func() { a.createProject(name) })
			}
		})
	})
}

func (a *App) renameRecordingModal(c *ui.Context) {
	ui.Modal(c.Key("rename-rec-modal"), &a.renameM.open, func() {
		ui.Text(c, sRenameRecTitle).FontSize(15).Bold()
		if ui.TextInput(c.Key("rename-rec-input"), &a.renameM.value).
			Placeholder(sRenameRecPlace).AutoFocus().Submitted() {
			id, val := a.renameM.targetID, a.renameM.value
			a.renameM.open = false
			a.later(func() { a.renameRecording(id, val) })
		}
		ui.Row(c).Gap(8).Justify(ui.End).Margin(4, 0, 0, 0).Children(func() {
			if ui.Button(c.Key("rename-rec-cancel"), sCancelBtn).Clicked() {
				a.renameM.open = false
			}
			if ui.PrimaryButton(c.Key("rename-rec-ok"), sConfirmBtn).Clicked() {
				id, val := a.renameM.targetID, a.renameM.value
				a.renameM.open = false
				a.later(func() { a.renameRecording(id, val) })
			}
		})
	})
}

func statusChip(c *ui.Context, label string, ok bool) {
	t := c.Theme()
	bg := softGreenBg(t)
	fg := greenText(t)
	if !ok {
		bg = softAmberBg(t)
		fg = amberText(t)
	}
	pillTag(c, label, bg, fg)
}

func pillTag(c *ui.Context, text string, bg, fg ui.Color) {
	ui.Box(c).Padding(2, 7).Radius(5).Background(bg).Children(func() {
		ui.Text(c, text).FontSize(11).TextColor(fg).SingleLine()
	})
}
