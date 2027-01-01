package main

import (
	"fmt"
	"os"
	"path/filepath"
	"shadow.local/agent/internal/notes"
)

func closeFolders(dirs []notes.Folder) {
	for _, d := range dirs {
		d.Root.Close()
	}
}
func (a *app) canEditPolicy() bool {
	return !a.selecting && !a.checking && a.cmdStop == nil && a.toolStop == nil && a.netStop == nil
}
func (a *app) canEditRoots() bool {
	if a.missing {
		return false
	}
	return a.canEditPolicy() && !a.projectLive()
}
func (a *app) addFolders(paths []string, external bool) bool {
	if external && a.root == nil {
		return false
	}
	if !a.canEditRoots() || !a.mayChange() {
		return false
	}
	var added []notes.Folder
	for _, path := range paths {
		if path == "" {
			closeFolders(added)
			a.status("请选择本机目录", true)
			return false
		}
		full, e := filepath.Abs(path)
		if e == nil {
			full, e = filepath.EvalSymlinks(full)
		}
		var r *os.Root
		if e == nil {
			r, e = os.OpenRoot(full)
		}
		if e != nil {
			closeFolders(added)
			a.failure(e)
			return false
		}
		if external {
			if err := notes.CheckExternal(r); err != nil {
				r.Close()
				closeFolders(added)
				a.failure(err)
				return false
			}
		}
		added = append(added, notes.Folder{Root: r, External: external})
	}
	old := len(a.folders)
	all := append(a.folders, added...)
	if e := notes.ValidateFolders(all); e != nil {
		closeFolders(added)
		a.failure(e)
		return false
	}
	a.folders = all
	if old == 0 {
		a.changePrimary()
	}
	a.renderRoots(old)
	a.mark()
	a.info(fmt.Sprintf("工作区 %d 个目录 · 外部 %d 个目录 · 请核对权限", len(a.folders)-a.externalCount(), a.externalCount()))
	return true
}
func (a *app) rootIndex() int {
	row := selectedRow(a.get("rootList"))
	if row == 0 {
		return -1
	}
	return int(rowIndex(row))
}
func (a *app) rootControls() {
	i := a.rootIndex()
	valid := i >= 0 && i < len(a.folders)
	extra := valid && i > 0
	outside := valid && a.folders[i].External
	limited := extra && a.folders[i].MediaOnly
	sensitive(a.get("addExternal"), flag(a.canEditRoots() && a.root != nil))
	can := a.canEditRoots()
	sensitive(a.get("promote"), flag(can && extra && !limited && !outside))
	sensitive(a.get("excludeRoot"), flag(a.canEditPolicy() && extra))
	sensitive(a.get("receiveRoot"), flag(a.canEditPolicy() && valid && !outside && !a.excluded[a.folders[i].Root]))
	receiveLabel := "允许接收媒体"
	if valid && a.receivers[a.folders[i].Root] {
		receiveLabel = "关闭媒体接收"
	}
	buttonLabel(a.get("receiveRoot"), receiveLabel)
	sensitive(a.get("limitRoot"), flag(a.canEditPolicy() && extra && !outside && !a.excluded[a.folders[i].Root]))
	removable := valid && (i != 0 || len(a.folders) < 2 || (!a.folders[1].MediaOnly && !a.folders[1].External))
	sensitive(a.get("removeRoot"), flag(can && removable))
	label := "仅共享媒体"
	ex := "排除此目录"
	if valid && a.excluded[a.folders[i].Root] {
		ex = "重新包含"
	}
	buttonLabel(a.get("excludeRoot"), ex)
	if limited {
		label = "恢复工作区权限"
	}
	buttonLabel(a.get("limitRoot"), label)
	message := "请添加或选择目录"
	if valid {
		message = a.folders[i].Root.Name()
		if !removable {
			message += " · 请先设置新的主目录或调整 r2 的权限"
		}
	}
	a.label("rootDetails", message)
}
func (a *app) projectSummary() string {
	count := 0
	for _, f := range a.folders {
		if !f.MediaOnly && !f.External && !a.excluded[f.Root] {
			count++
		}
	}
	if checkActive(a.get("projectPrograms")) != 0 {
		return fmt.Sprintf("自主运行 · %d 个项目内可直接运行程序、读写及删除文件，含隐藏文件。禁止联网。", count)
	}
	return fmt.Sprintf("将直接读写 %d 个项目 · 仅媒体目录除外", count)
}
func (a *app) renderRoots(selected int) {
	if checkActive(a.get("projectMode")) != 0 {
		a.label("snapshotName", a.projectSummary())
	}
	if len(a.receivers) == 0 {
		a.label("receiveSummary", "未开启媒体接收")
	} else {
		a.label("receiveSummary", fmt.Sprintf("可接收媒体 · %d 个目录", len(a.receivers)))
	}
	list := a.get("rootList")
	for w := firstChild(list); w != 0; w = firstChild(list) {
		listRemove(list, w)
	}
	for i, f := range a.folders {
		scope := "跟随工作区"
		if f.External {
			scope = "外部 · 只读"
		} else if i == 0 {
			scope = "主目录"
		} else if f.MediaOnly {
			scope = "仅媒体"
		}
		if a.receivers[f.Root] {
			scope += " · 可接收媒体"
		}
		if a.excluded[f.Root] {
			scope = "本 Agent 已排除"
		}
		row := newLabel(fmt.Sprintf("%d     %s     ·     %s", i+1, scope, f.Root.Name()))
		align(row, 0)
		ellipsize(row, 2)
		chars(row, 60)
		listAppend(list, row)
	}
	if len(a.folders) > 0 {
		a.label("folderSummary", fmt.Sprintf("主目录 r1   ·   工作区 %d   ·   外部 %d", len(a.folders)-a.externalCount(), a.externalCount()))
		selectRow(list, rowAt(list, int32(min(selected, len(a.folders)-1))))
	} else {
		a.label("folderSummary", "工作区 · 暂无目录")
	}
	if a.externalCount() == 0 {
		setCheck(a.get("externalMode"), 0)
	}
	a.toolsControls()
	a.rootControls()
}
func (a *app) externalCount() int {
	n := 0
	for _, f := range a.folders {
		if f.External {
			n++
		}
	}
	return n
}
func (a *app) wireRoots() {
	a.receivers = make(map[*os.Root]bool)
	stackAdd(a.get("stack"), a.get("roots"), "roots")
	a.click("manage", func() { a.page("roots"); a.rootControls() })
	a.click("doneRoots", func() { a.page("tools") })
	on(a.get("rootList"), "selected-rows-changed", a.rootControls)
	for _, name := range []string{"promote", "removeRoot", "excludeRoot", "limitRoot", "receiveRoot"} {
		a.click(name, func() {
			i := a.rootIndex()
			if !a.canEditPolicy() || ((name == "removeRoot" || name == "promote") && !a.canEditRoots()) || i < 0 || i >= len(a.folders) || !a.mayChange() {
				return
			}
			if a.folders[i].External && name != "excludeRoot" && name != "removeRoot" {
				return
			}
			switch name {
			case "excludeRoot":
				if i == 0 {
					return
				}
				r := a.folders[i].Root
				a.excluded[r] = !a.excluded[r]
				if a.excluded[r] {
					delete(a.receivers, r)
				}
			case "receiveRoot":
				r := a.folders[i].Root
				if a.receivers[r] {
					delete(a.receivers, r)
				} else {
					a.receivers[r] = true
				}
			case "limitRoot":
				if i == 0 {
					return
				}
				a.folders[i].MediaOnly = !a.folders[i].MediaOnly
			case "promote":
				if i == 0 || a.folders[i].MediaOnly {
					return
				}
				delete(a.excluded, a.folders[i].Root)
				a.folders[0], a.folders[i] = a.folders[i], a.folders[0]
				i = 0
				a.changePrimary()
			case "removeRoot":
				if i == 0 && len(a.folders) > 1 && (a.folders[1].MediaOnly || a.folders[1].External) {
					return
				}
				delete(a.excluded, a.folders[i].Root)
				delete(a.receivers, a.folders[i].Root)
				a.folders[i].Root.Close()
				a.folders = append(a.folders[:i], a.folders[i+1:]...)
				if i == 0 {
					if len(a.folders) > 0 {
						delete(a.excluded, a.folders[0].Root)
					}
					a.changePrimary()
				}
			}
			a.renderRoots(i)
			a.mark()
			a.info("工作区已更新，请核对目录与本次权限")
		})
	}
}
