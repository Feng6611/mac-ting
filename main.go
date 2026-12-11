// Ting (听录) is a local Chinese field-research audio transcription and
// proofreading app built with MyGo's native UI and offline sherpa-onnx models.
package main

import (
	"log"
	"os"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/zh-Hans"
	"github.com/egoist/mygo/ui"

	"ting/internal/core"
	"ting/internal/fake"
	"ting/internal/model"
	tingui "ting/internal/ui"
)

// openService returns the real SQLite + local-ASR core service, or the
// in-memory fake service when TING_FAKE=1.
func openService() (model.Service, error) {
	if os.Getenv("TING_FAKE") == "1" {
		return fake.New(), nil
	}
	return core.Open(core.Options{})
}

func main() {
	// MyGo runs the app in binding generation mode before the ASR build
	// command. The native UI has no bindings and needs no database in that mode.
	if os.Getenv("MYGO_GENERATE") != "" {
		if err := mygo.App.Run(); err != nil {
			log.Fatal(err)
		}
		return
	}

	svc, err := openService()
	if err != nil {
		log.Fatal(err)
	}
	defer svc.Close()

	app := tingui.New(svc)
	defer app.Close()

	mygo.App.SetLanguages("zh-Hans")

	mygo.App.WhenReady(func() {
		mygo.App.SetMenu(app.MenuBar())
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:          "听录",
			Width:          1280,
			Height:         820,
			MinWidth:       960,
			MinHeight:      600,
			TitleBarStyle:  mygo.TitleBarHiddenInset,
			TitleBarHeight: 52,
			Vibrancy:       mygo.VibrancySidebar,
			StateKey:       "main",
			Content:        ui.View(app.View),
		})
		app.Attach(tingui.Hooks{
			Post:       win.Update,
			Invalidate: win.Invalidate,
			OpenFiles: func() ([]string, error) {
				return mygo.Dialog.Open(mygo.OpenDialogOptions{
					Parent:   win,
					Title:    "选择要导入的音视频文件",
					Multiple: true,
					Filters: []mygo.FileFilter{{
						Name:       "音视频文件",
						Extensions: []string{"m4a", "mp3", "wav", "flac", "aac", "ogg", "opus", "amr", "wma", "mp4", "mov", "mkv", "webm"},
					}},
				})
			},
			OpenFolder: func() ([]string, error) {
				return mygo.Dialog.Open(mygo.OpenDialogOptions{
					Parent:    win,
					Title:     "选择包含调研录音的文件夹",
					Directory: true,
					Multiple:  true,
				})
			},
			SavePath: func(defaultName, ext string) (string, error) {
				return mygo.Dialog.Save(mygo.SaveDialogOptions{
					Parent:            win,
					Title:             "导出逐字稿",
					DefaultPath:       defaultName,
					CreateDirectories: true,
					Filters:           []mygo.FileFilter{{Name: ext, Extensions: []string{ext}}},
				})
			},
			PickDir: func() (string, error) {
				dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
					Parent:    win,
					Title:     "选择批量导出目录",
					Directory: true,
				})
				if err != nil || len(dirs) == 0 {
					return "", err
				}
				return dirs[0], nil
			},
		})
		app.Start()
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
