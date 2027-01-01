package main

import (
	"github.com/ebitengine/purego"
	"os"
)

func (a *app) wireAdmin() {
	on(a.get("allowAdmin"), "toggled", func() {
		if checkActive(a.get("allowAdmin")) == 0 {
			return
		}
		if _, err := os.Stat("/usr/bin/pkexec"); err != nil {
			setCheck(a.get("allowAdmin"), 0)
			a.info("未找到 /usr/bin/pkexec。请检查 polkit 安装。")
			return
		}
		a.info("在线 Agent 可申请单次管理员操作。请在本机核对每次请求，认证由桌面代理处理。")
	})
	on(a.get("adminDisconnect"), "clicked", func() {
		if a.adminPending != nil && a.toolStop != nil {
			a.toolStop()
		}
		a.answerAdmin(false)
	})
	on(a.get("discardProposal"), "clicked", a.discardProposal)
	on(a.get("adminReject"), "clicked", func() { a.answerAdmin(false) })
	on(a.get("adminAccept"), "clicked", func() { a.answerAdmin(true) })
	signalConnect(a.get("adminReview"), "close-request", purego.NewCallback(func(w, u uintptr) uintptr { a.answerAdmin(false); return 1 }), 0, 0, 0)
}

// Only GTK button events may import into the local command editor. Importing
// never presses Run, enables polkit, or sends local output to a peer.
func (a *app) discardProposal() {
	if !a.imported {
		return
	}
	a.imported = false
	editSet(a.get("line"), a.originalLine)
	a.originalLine = ""
	visible(a.get("discardProposal"), 0)
	setCheck(a.get("localAdmin"), 0)
}

func (a *app) answerAdmin(accept bool) {
	q := a.adminPending
	if q == nil {
		return
	}
	a.adminPending = nil
	visible(a.get("adminReview"), 0)
	if q.Draft != nil && (a.cmdStop != nil || a.imported) {
		accept = false
	}
	var ok bool
	if e := a.client.Call("Hub.Decide", Decision{a.cfg.Active, q.Request, accept}, &ok); e != nil {
		a.failure(e)
		return
	}
	if !accept || !ok || q.Draft == nil {
		return
	}
	a.originalLine = editText(a.get("line"))
	a.imported = true
	setCheck(a.get("localAdmin"), 0)
	editSet(a.get("line"), q.Draft.Line)
	if editText(a.get("line")) != q.Draft.Line {
		a.discardProposal()
		a.info("命令未能完整导入，已撤下。")
		return
	}
	visible(a.get("discardProposal"), 1)
	a.page("run")
	focus(a.get("discardProposal"))
	a.info("草稿已导入，尚未执行。请在本机核对程序与全部参数。")
}
func (a *app) showPrompt(q *Review, fp string) {
	if q == nil {
		if a.adminPending != nil {
			a.adminPending = nil
			visible(a.get("adminReview"), 0)
		}
		return
	}
	if a.adminPending != nil {
		return
	}
	a.adminPending = q
	draft, id, title, impact, body := q.Draft, q.Request, q.Title, q.Impact, q.Body
	caption, button, foot := "在线 Agent 申请管理员权限", "继续认证", "仅批准这一次操作。请只在系统认证窗口中输入密码。"
	if draft != nil {
		caption, button, foot = "在线 Agent 提交草稿", "导入本机命令", "导入只填入编辑框。是否以管理员身份运行由你在本机决定。"
		if a.cmdStop != nil || a.imported {
			foot = "本机命令正在运行或已有草稿。请先拒绝本次导入。"
		}
	}
	sensitive(a.get("adminAccept"), flag(draft == nil || a.cmdStop == nil && !a.imported))
	buttonLabel(a.get("adminAccept"), button)
	a.label("adminFoot", foot)
	a.label("adminSource", a.agent().Name+"  ·  "+caption+"   ·   "+fp+"   /   "+id[:8])
	a.label("adminTitle", title)
	a.label("adminImpact", impact)
	a.label("adminCommand", body)
	a.addLog("等待本机确认    " + title + "    " + id[:8])
	present(a.get("adminReview"))
	focus(a.get("adminReject"))
}
