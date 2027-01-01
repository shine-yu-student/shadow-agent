package main

import (
	"fmt"
	"github.com/ebitengine/purego"
	"shadow.local/agent/internal/notes"
	"strings"
)

func closeMedia(items []*notes.Media) {
	for _, m := range items {
		m.Close()
	}
}
func (a *app) clearMedia() {
	closeMedia(a.media)
	a.media = nil
	a.label("mediaState", "可另选照片、音频或视频")
	sensitive(a.get("clearMedia"), 0)
}
func (a *app) prepareMedia(paths []string) {
	if len(paths) == 0 || a.toolStop != nil || a.selecting {
		return
	}
	if len(paths)+len(a.media) > 64 {
		a.status("单次会话最多选择 64 个文件", true)
		return
	}
	a.selecting = true
	a.controls()
	a.info("正在本机核对媒体文件，尚未发送…")
	base := len(a.media)
	a.background(func() {
		var added []*notes.Media
		var err error
		for i, p := range paths {
			var m *notes.Media
			m, err = notes.OpenMedia(a.ctx, p, base+i+1)
			if err != nil {
				break
			}
			added = append(added, m)
		}
		if err != nil {
			closeMedia(added)
		}
		a.post(func() {
			a.selecting = false
			if err != nil {
				a.failure(err)
				a.controls()
				return
			}
			a.media = append(a.media, added...)
			var names []string
			for _, m := range a.media {
				names = append(names, m.Name)
			}
			a.label("mediaState", fmt.Sprintf("只读 · %d 项 · %s", len(a.media), strings.Join(names, "、")))
			setBuffer(a.get("toolLog"), "授权后可读取以下原件和元数据，内容经中继传输。\n"+strings.Join(names, "\n"))
			a.info("请核对选择。可清空后重新选择，断开时自动移除共享。")
			a.controls()
		})
	})
}
func (a *app) wireMedia() {
	cb := purego.NewCallback(func(d widget, resp int32, _ uintptr) uintptr {
		var paths []string
		if resp == -3 {
			files := chooserFiles(d)
			if files != 0 {
				n := modelCount(files)
				if n > 64 {
					a.status("最多可选 64 个文件", true)
				} else {
					for i := uint32(0); i < n; i++ {
						f := modelItem(files, i)
						if f != 0 {
							paths = append(paths, take(filePath(f)))
							unref(f)
						}
					}
				}
				unref(files)
			}
		}
		nativeDestroy(d)
		unref(d)
		a.dialog = 0
		a.prepareMedia(paths)
		return 0
	})
	a.click("pickMedia", func() {
		if a.dialog != 0 || a.selecting || a.toolStop != nil {
			return
		}
		d := chooserNew("选择只读共享的照片、音频或视频", a.window, 0, "添加", "取消")
		a.dialog = d
		setModal(d, 1)
		setMultiple(d, 1)
		signalConnect(d, "response", cb, 0, 0, 0)
		nativeShow(d)
	})
	a.click("clearMedia", func() {
		if a.toolStop == nil && !a.selecting {
			a.clearMedia()
			setBuffer(a.get("toolLog"), "已清空媒体选择。")
			a.info("已移除媒体共享，原件保留在本机。")
		}
	})
}
