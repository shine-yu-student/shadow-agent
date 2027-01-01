package main

import (
	"fmt"
	"github.com/ebitengine/purego"
	"slices"
	"strings"
)

var themes = []string{"system", "light", "dark"}
var proxies = []string{"system", "direct", "manual"}

func (a *app) appearance() {
	p := a.cfg.Preferences
	dark := p.Theme == "dark"
	if p.Theme == "system" {
		var color [4]float32
		sampleColor(styleContext(a.get("themeSample")), &color)
		dark = color[0]+color[1]+color[2] > 1.7
	}
	key := fmt.Sprint(p.Font, dark, p.Compact)
	if key == a.themeKey {
		return
	}
	a.themeKey = key
	rules := style + fmt.Sprintf("\nwindow.app, .app .folder, .app textview.editor {font-size:%dpx;} .app .sub,.app list row{font-size:%dpx;} .app .headline{font-size:%dpx;} .app .small{font-size:%dpx;}\n", p.Font, p.Font-1, p.Font+10, p.Font-2)
	if p.Compact {
		rules += ".app .panel{padding:11px 14px;} .app .toolbar{padding:9px 20px;} .app .stage{margin:13px 20px;} .app button.nav{padding:6px 10px;} .app list row{padding:5px 7px;}"
	}
	loadCSS(a.css, rules, -1)
	for _, id := range []string{"window", "settings", "profileEditor", "adminReview"} {
		if dark {
			addClass(a.get(id), "dark")
		} else {
			removeClass(a.get(id), "dark")
		}
	}
}
func (a *app) fillPrefs(p Preferences) {
	comboSet(a.get("theme"), int32(slices.Index(themes, p.Theme)))
	comboSet(a.get("font"), int32(p.Font-12))
	setCheck(a.get("compact"), flag(p.Compact))
	setCheck(a.get("restore"), flag(p.Restore))
	comboSet(a.get("proxyMode"), int32(slices.Index(proxies, p.ProxyMode)))
	editSet(a.get("proxy"), p.Proxy)
	setCheck(a.get("remember"), flag(p.Remember))
	setCheck(a.get("forget"), 0)
	editSet(a.get("saveKey"), "")
	a.label("settingsError", "")
	text := "未保存"
	if a.view.HasKey {
		text = "已保存在本机"
	}
	a.label("keyState", text)
	a.prefsControls()
}
func (a *app) prefsControls() {
	sensitive(a.get("proxy"), flag(comboGet(a.get("proxyMode")) == 2))
	sensitive(a.get("saveKey"), flag(a.checked("remember") && !a.checked("forget")))
	sensitive(a.get("forget"), flag(a.view.HasKey))
}
func (a *app) setupSettings() {
	closeDialog := func() { editSet(a.get("saveKey"), ""); visible(a.get("settings"), 0) }
	a.click("settingsOpen", func() {
		if !a.flush() {
			return
		}
		a.fillPrefs(a.cfg.Preferences)
		present(a.get("settings"))
	})
	signalConnect(a.get("settings"), "close-request", purego.NewCallback(func(w, u uintptr) uintptr { closeDialog(); return 1 }), 0, 0, 0)
	a.click("dismiss", closeDialog)
	a.click("defaults", func() { a.fillPrefs(initial().Preferences) })
	on(a.get("proxyMode"), "changed", a.prefsControls)
	for _, id := range []string{"remember", "forget"} {
		on(a.get(id), "toggled", a.prefsControls)
	}
	a.click("saveSettings", func() {
		c := cloneConfig(a.cfg)
		p := Preferences{Theme: themes[comboGet(a.get("theme"))], Font: 12 + int(comboGet(a.get("font"))), Compact: a.checked("compact"), Restore: a.checked("restore"), ProxyMode: proxies[comboGet(a.get("proxyMode"))], Remember: a.checked("remember")}
		if p.ProxyMode == "manual" {
			p.Proxy = strings.TrimSpace(editText(a.get("proxy")))
		}
		c.Preferences = p
		forget := a.checked("forget") || !p.Remember
		key := ""
		if !forget {
			key = strings.TrimSpace(editText(a.get("saveKey")))
		}
		if e := a.commit(c, key, forget); e != nil {
			a.label("settingsError", e.Error())
			return
		}
		closeDialog()
		a.appearance()
		a.poll()
		a.info("全局设置已保存，代理变更从下次连接起生效。")
	})
}
