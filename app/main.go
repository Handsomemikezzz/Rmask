package main

import (
	"embed"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/logger"
	"github.com/wailsapp/wails/v2/pkg/menu"
	"github.com/wailsapp/wails/v2/pkg/menu/keys"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	app := NewApp()

	// The app menu carries the Edit commands (copy, paste and undo in text
	// fields need them on macOS) and Rmask's own shortcuts, which the UI
	// receives as events.
	appMenu := menu.NewMenu()
	appMenu.Append(menu.AppMenu())
	appMenu.Append(menu.EditMenu())
	nav := appMenu.AddSubmenu("Go")
	emit := func(name string) func(*menu.CallbackData) {
		return func(*menu.CallbackData) { runtime.EventsEmit(app.ctx, "menu", name) }
	}
	nav.AddText("Mask", keys.CmdOrCtrl("1"), emit("mask"))
	nav.AddText("Restore", keys.CmdOrCtrl("2"), emit("restore"))
	nav.AddText("Vault", keys.CmdOrCtrl("3"), emit("vault"))
	nav.AddText("Settings", keys.CmdOrCtrl(","), emit("settings"))
	actions := appMenu.AddSubmenu("Actions")
	actions.AddText("Copy Result", keys.CmdOrCtrl("return"), emit("copy"))
	actions.AddText("Paste from Clipboard", keys.Combo("v", keys.CmdOrCtrlKey, keys.ShiftKey), emit("paste"))
	actions.AddText("Mask Selection", keys.CmdOrCtrl("m"), emit("mask-selection"))
	actions.AddText("Clear", keys.CmdOrCtrl("k"), emit("clear"))
	appMenu.Append(menu.WindowMenu())

	err := wails.Run(&options.App{
		Title:     "Rmask",
		Width:     1280,
		Height:    820,
		MinWidth:  980,
		MinHeight: 640,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		Menu:               appMenu,
		BackgroundColour:   &options.RGBA{R: 0, G: 0, B: 0, A: 0},
		OnStartup:          app.startup,
		OnShutdown:         app.shutdown,
		LogLevel:           logger.ERROR,
		LogLevelProduction: logger.ERROR,
		Bind:               []interface{}{app},
		Mac: &mac.Options{
			TitleBar:             mac.TitleBarHiddenInset(),
			WebviewIsTransparent: true,
			WindowIsTranslucent:  true,
			About: &mac.AboutInfo{
				Title:   "Rmask " + version,
				Message: "Protect your secrets before sharing with AI.\nEverything stays on this Mac.",
			},
		},
	})
	if err != nil {
		println("Error:", err.Error())
	}
}
