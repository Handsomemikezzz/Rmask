package main

import (
	"strings"

	"github.com/wailsapp/wails/v2/pkg/menu"
	"github.com/wailsapp/wails/v2/pkg/menu/keys"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// Languages the UI is translated into. "" in the settings follows the system.
const (
	langEN = "en"
	langZH = "zh"
)

func validLanguage(l string) bool { return l == "" || l == langEN || l == langZH }

// uiLanguage is the language in use: the user's choice, else the system's.
func (a *App) uiLanguage() string {
	if a.settings.Language != "" {
		return a.settings.Language
	}
	return systemLanguage()
}

// systemLanguage maps the user's first preferred macOS language to a UI one.
func systemLanguage() string {
	if strings.HasPrefix(strings.ToLower(preferredLanguage()), "zh") {
		return langZH
	}
	return langEN
}

type menuText struct {
	goMenu, mask, restore, vault, proxy, settings    string
	actions, copyResult, paste, maskSelection, clear string
}

var menuTexts = map[string]menuText{
	langEN: {"Go", "Mask", "Restore", "Vault", "Local Proxy", "Settings…",
		"Actions", "Copy Result", "Paste from Clipboard", "Mask Selection", "Clear"},
	langZH: {"前往", "脱敏", "还原", "映射库", "本地代理", "设置…",
		"操作", "复制结果", "从剪贴板粘贴", "脱敏所选内容", "清空"},
}

// buildMenu makes the app menu. The Edit commands (copy, paste and undo in
// text fields need them on macOS) come from Wails; Rmask's own shortcuts are
// sent to the UI as "menu" events.
func (a *App) buildMenu(lang string) *menu.Menu {
	t, ok := menuTexts[lang]
	if !ok {
		t = menuTexts[langEN]
	}
	emit := func(name string) func(*menu.CallbackData) {
		return func(*menu.CallbackData) {
			if a.ctx != nil {
				runtime.EventsEmit(a.ctx, "menu", name)
			}
		}
	}
	m := menu.NewMenu()
	m.Append(menu.AppMenu())
	m.Append(menu.EditMenu())
	nav := m.AddSubmenu(t.goMenu)
	nav.AddText(t.mask, keys.CmdOrCtrl("1"), emit("mask"))
	nav.AddText(t.restore, keys.CmdOrCtrl("2"), emit("restore"))
	nav.AddText(t.vault, keys.CmdOrCtrl("3"), emit("vault"))
	nav.AddText(t.proxy, keys.CmdOrCtrl("4"), emit("proxy"))
	nav.AddText(t.settings, keys.CmdOrCtrl(","), emit("settings"))
	act := m.AddSubmenu(t.actions)
	act.AddText(t.copyResult, keys.CmdOrCtrl("return"), emit("copy"))
	act.AddText(t.paste, keys.Combo("v", keys.CmdOrCtrlKey, keys.ShiftKey), emit("paste"))
	act.AddText(t.maskSelection, keys.CmdOrCtrl("m"), emit("mask-selection"))
	act.AddText(t.clear, keys.CmdOrCtrl("k"), emit("clear"))
	m.Append(menu.WindowMenu())
	return m
}

// SetLanguage saves the UI language ("" follows the system) and rebuilds the
// menus in it. It returns the language now in use.
func (a *App) SetLanguage(lang string) (string, error) {
	if !validLanguage(lang) {
		return "", errInvalidLanguage
	}
	a.mu.Lock()
	a.settings.Language = lang
	a.saveSettings()
	use := a.uiLanguage()
	a.mu.Unlock()
	if a.ctx != nil {
		runtime.MenuSetApplicationMenu(a.ctx, a.buildMenu(use))
		runtime.MenuUpdateApplicationMenu(a.ctx)
		runtime.EventsEmit(a.ctx, "language", use, lang)
	}
	return use, nil
}
