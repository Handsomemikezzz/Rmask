package main

import (
	"embed"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/logger"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	app := NewApp()

	// settings are read before the window opens, so the menus and the About
	// panel start in the chosen language
	app.dataDir = dataDir()
	app.loadSettings()
	lang := app.uiLanguage()
	about := "Protect your secrets before sharing with AI.\nEverything stays on this Mac."
	if lang == langZH {
		about = "分享给 AI 之前，先保护好你的密钥。\n所有数据都留在这台 Mac 上。"
	}

	err := wails.Run(&options.App{
		Title:     "Rmask",
		Width:     1180,
		Height:    760,
		MinWidth:  760,
		MinHeight: 480,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		Menu:               app.buildMenu(lang),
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
				Message: about,
			},
		},
	})
	if err != nil {
		println("Error:", err.Error())
	}
}
