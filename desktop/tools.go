package main

import (
	"fmt"
	"runtime"
	"shadow.local/agent/internal/notes"
	"strings"
	"time"
)

func (a *app) toolsControls() {
	active := a.toolStop != nil
	project := checkActive(a.get("projectMode")) != 0
	can := a.root != nil && !a.selecting && !a.checking && a.netStop == nil && !active
	primaryAllowed := a.root != nil && len(a.folders) > 0 && !a.excluded[a.root] && !a.folders[0].MediaOnly
	sensitive(a.get("authorize"), flag(can && primaryAllowed && (!project || a.cmdStop == nil)))
	sensitive(a.get("pickMedia"), flag(can))
	sensitive(a.get("clearMedia"), flag(can && len(a.media) > 0))
	editable := can || (active && a.canEditRoots() && a.view.States[a.cfg.Active].Ready)
	sensitive(a.get("projectMode"), flag(editable))
	sensitive(a.get("folderMedia"), flag(editable))
	live := checkActive(a.get("projectPrograms")) != 0
	sensitive(a.get("projectPrograms"), flag(editable && runtime.GOOS == "linux"))
	sensitive(a.get("allowAdmin"), flag(editable && runtime.GOOS == "linux" && !live))
	sensitive(a.get("externalMode"), flag(a.canEditRoots() && a.root != nil && a.externalCount() > 0))
	sensitive(a.get("buildMode"), flag(editable && project))
	sensitive(a.get("snapshot"), flag(can && a.doc.Exists && !project))
	sensitive(a.get("pairCode"), flag(!active && a.netStop == nil))
	sensitive(a.get("toolsKey"), flag(!active && a.netStop == nil))
	visible(a.get("authorize"), flag(!active))
	visible(a.get("retryTools"), flag(active && a.view.States[a.cfg.Active].CanRetry))
	for _, id := range []string{"endTools", "haltTools"} {
		visible(a.get(id), flag(active))
	}
	visible(a.get("clearSnap"), flag(a.shared != nil && !active))
	visible(a.get("showTools"), flag(a.toolFolder != ""))
}
func (a *app) clearSnapshot() {
	a.shared = nil
	a.label("snapshotName", "默认不共享原文件。可在「文件」页选择「共享副本」。")
	visible(a.get("clearSnap"), 0)
}
func (a *app) resetTools() {
	clear(a.receivers)
	a.clearMedia()
	setCheck(a.get("projectMode"), 0)
	setCheck(a.get("folderMedia"), 0)
	setCheck(a.get("externalMode"), 0)
	setCheck(a.get("allowAdmin"), 0)
	setCheck(a.get("projectPrograms"), 0)
	setCheck(a.get("buildMode"), 0)
	a.clearSnapshot()
	a.toolFolder = ""
	a.toolHistory = ""
	a.label("toolsCount", "已完成 0 项")
	a.label("toolsState", "尚未开启")
	setBuffer(a.get("toolLog"), "等待授权。这里只记录操作类型和结果，不显示文件内容。")
	editSet(a.get("toolsKey"), "")
}
func (a *app) wireTools() {
	a.wireAdmin()
	on(a.get("projectPrograms"), "toggled", func() {
		if a.suppress {
			return
		}
		if checkActive(a.get("projectPrograms")) != 0 {
			if checkActive(a.get("projectMode")) == 0 {
				setCheck(a.get("projectMode"), 1)
			}
			setCheck(a.get("allowAdmin"), 0)
			a.info("项目内可运行程序、读写和删除文件，含隐藏文件。请仅选择专用项目目录。")
		}
		if a.root != nil && checkActive(a.get("projectMode")) != 0 {
			a.label("snapshotName", a.projectSummary())
		}
		a.toolsControls()
	})
	on(a.get("externalMode"), "toggled", func() {
		if checkActive(a.get("externalMode")) != 0 {
			a.info("外部配置和日志可能包含隐私数据。请在管理目录中核对所选范围。")
		}
	})
	on(a.get("folderMedia"), "toggled", func() {
		if checkActive(a.get("folderMedia")) != 0 && a.root != nil {
			a.info(fmt.Sprintf("将共享工作区 %d 个目录及子目录的媒体原件，包含新增文件", len(a.folders)-a.externalCount()))
		} else {
			a.info("未启用媒体目录共享。")
		}
	})
	on(a.get("projectMode"), "toggled", func() {
		if a.suppress {
			return
		}
		setCheck(a.get("buildMode"), 0)
		if checkActive(a.get("projectMode")) == 0 {
			setCheck(a.get("projectPrograms"), 0)
		}
		a.clearSnapshot()
		if checkActive(a.get("projectMode")) != 0 && a.root != nil {
			a.label("snapshotName", a.projectSummary())
			a.info("允许编辑项目文本并移入本机备份。文件通过中继共享，请先移除敏感内容。")
		}
		a.toolsControls()
	})
	on(a.get("pairCode"), "changed", func() {
		if a.toolStop != nil {
			return
		}
		code := strings.TrimSpace(editText(a.get("pairCode")))
		if code == "" {
			a.label("pairFingerprint", "等待配对码")
			return
		}
		invite, e := notes.ParseInvite(a.cfg.Preferences.Relay, code, time.Now())
		if e != nil {
			a.label("pairFingerprint", "请核对配对码")
			a.status(e.Error(), true)
			return
		}
		a.label("pairFingerprint", invite.Fingerprint())
		a.info(fmt.Sprintf("请核对指纹 %s。配对码在本地时间 %s 前有效。", invite.Fingerprint(), time.Unix(invite.Until, 0).Format("15:04:05")))
	})
	on(a.get("pairCode"), "activate", func() {
		if a.view.HasKey {
			focus(a.get("authorize"))
		} else {
			focus(a.get("toolsKey"))
		}
	})
	on(a.get("toolsKey"), "activate", a.openTools)
	a.click("authorize", a.openTools)
	a.click("retryTools", func() {
		if !a.flush() {
			return
		}
		var n int
		if e := a.client.Call("Hub.Retry", a.cfg.Active, &n); e != nil {
			a.failure(e)
			return
		}
		a.poll()
	})
	a.click("clearSnap", a.clearSnapshot)
	a.click("snapshot", func() {
		if !a.doc.Exists || a.toolStop != nil || a.selecting || a.netStop != nil {
			return
		}
		if a.dirty() {
			a.status("请先保存或还原修改，再选择要共享的文本", true)
			return
		}
		if editText(a.get("name")) != a.doc.Name {
			a.status("文件名已变更，请先打开要共享的文件", true)
			return
		}
		name := a.doc.Name
		a.clearSnapshot()
		ready := func(snapshot *notes.Snapshot, err error) {
			a.selecting = false
			a.controls()
			if err != nil {
				a.failure(err)
				return
			}
			a.shared = snapshot
			a.label("snapshotName", fmt.Sprintf("只读副本 input.txt  ·  %d B  ·  %s", snapshot.Size, name))
			visible(a.get("clearSnap"), 1)
			a.page("tools")
			a.info("授权后，Work 可以读取这份副本。原文件保持不变。")
		}
		if a.large {
			root := a.root
			a.selecting = true
			a.controls()
			a.info("正在本机校验完整文件，尚未共享。")
			a.background(func() {
				snapshot, err := notes.Select(a.ctx, root, name)
				a.post(func() { ready(snapshot, err) })
			})
			return
		}
		if !notes.TextOK(a.doc.Body) {
			a.status("只可共享普通 UTF-8 文本", true)
			return
		}
		ready(notes.FromText(a.doc.Body), nil)
	})
	for _, id := range []string{"endTools", "haltTools"} {
		a.click(id, func() {
			if a.toolStop != nil {
				a.toolStop()
				a.label("toolsState", "正在断开…")
			}
		})
	}
	a.click("showTools", func() {
		if a.root == nil || a.toolFolder == "" {
			return
		}
		a.refresh(a.toolFolder)
		a.page("files")
	})
}
func (a *app) addLog(msg string) {
	a.toolHistory = time.Now().Format("15:04:05") + "   " + msg + "\n" + a.toolHistory
	if len(a.toolHistory) > 18000 {
		lines := strings.SplitN(a.toolHistory, "\n", 161)
		if len(lines) > 160 {
			a.toolHistory = strings.Join(lines[:160], "\n") + "\n"
		}
	}
	setBuffer(a.get("toolLog"), a.toolHistory)
}

func (a *app) openTools() { a.authorize(false) }
