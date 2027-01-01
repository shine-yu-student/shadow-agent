package main

import (
	"fmt"
	"github.com/ebitengine/purego"
	"os"
	"path/filepath"
	"shadow.local/agent/internal/desk"
	"shadow.local/agent/internal/notes"
	"slices"
	"strings"
	"time"
)

func (a *app) project() *Project { p, _ := a.cfg.find(a.cfg.Active); return p }
func (a *app) agent() *Agent     { _, u := a.cfg.find(a.cfg.Active); return u }
func (a *app) projectLive() bool {
	for _, u := range a.project().Agents {
		if a.view.States[u.ID].Live {
			return true
		}
	}
	return false
}
func (a *app) mark() {
	if !a.suppress {
		a.changed = true
	}
}
func (a *app) checked(id string) bool { return checkActive(a.get(id)) != 0 }

// A shared primary root change must not silently turn an excluded or
// media-only folder into a writable root for another agent.
func (p *Project) updateFolders(roots []FolderSpec) {
	if slices.Equal(p.Folders, roots) {
		return
	}
	reset := len(roots) == 0 || len(p.Folders) == 0 || p.Folders[0] != roots[0]
	hasExternal := slices.ContainsFunc(roots, func(d FolderSpec) bool { return d.External })
	for i := range p.Agents {
		peer := &p.Agents[i]
		if reset {
			peer.Policy = Permissions{Folders: map[string]Access{}}
			continue
		}
		updated := map[string]Access{}
		for _, d := range roots {
			rights := peer.Policy.Folders[d.Path]
			if !slices.Contains(p.Folders, d) {
				rights = Access{Exclude: true}
			}
			if rights != (Access{}) {
				updated[d.Path] = rights
			}
		}
		peer.Policy.Folders = updated
		if !hasExternal {
			peer.Policy.External = false
		}
	}
	p.Folders = roots
}

// Unlike a cold primary replacement, a hot folder change preserves each
// peer's existing capabilities and explicit path-specific restrictions. New
// paths are excluded by default, including for non-selected active peers.
func (p *Project) updateFoldersHot(roots []FolderSpec) {
	if slices.Equal(p.Folders, roots) {
		return
	}
	hasExternal := slices.ContainsFunc(roots, func(d FolderSpec) bool { return d.External })
	for i := range p.Agents {
		peer := &p.Agents[i]
		updated := map[string]Access{}
		for _, d := range roots {
			rights := peer.Policy.Folders[d.Path]
			if !slices.Contains(p.Folders, d) {
				rights = Access{Exclude: true}
			}
			if rights != (Access{}) {
				updated[d.Path] = rights
			}
		}
		peer.Policy.Folders = updated
		if !hasExternal {
			peer.Policy.External = false
		}
	}
	p.Folders = roots
}

func (a *app) capture() {
	if a.missing || a.suppress {
		return
	}
	p, u := a.cfg.find(a.cfg.Active)
	var roots []FolderSpec
	v := Permissions{Project: a.checked("projectMode"), Build: a.checked("buildMode"), Programs: a.checked("projectPrograms"), Media: a.checked("folderMedia"), External: a.checked("externalMode"), Admin: a.checked("allowAdmin"), Folders: map[string]Access{}}
	for _, f := range a.folders {
		path := f.Root.Name()
		roots = append(roots, FolderSpec{path, f.External})
		if rights := (Access{f.MediaOnly, a.receivers[f.Root], a.excluded[f.Root]}); rights != (Access{}) {
			v.Folders[path] = rights
		}
	}
	if a.projectLive() {
		p.updateFoldersHot(roots)
	} else {
		p.updateFolders(roots)
	}
	if !a.view.States[u.ID].Live {
		u.Policy = v
	} else {
		u.Policy.Folders = v.Folders
		u.Policy.External = v.External
	}
}
func (a *app) commit(c Config, key string, forget bool) error {
	var s Settings
	if e := a.client.Call("Hub.Save", Revision{c, key, forget}, &s); e != nil {
		return e
	}
	a.cfg = s.Config
	a.view.HasKey = s.HasKey
	a.changed = false
	return nil
}
func (a *app) flush() bool {
	if !a.changed {
		return true
	}
	old := cloneConfig(a.cfg)
	a.capture()
	if e := a.commit(a.cfg, "", false); e != nil {
		a.cfg = old
		a.changed = false
		a.activate()
		a.failure(e)
		return false
	}
	return true
}
func (a *app) activate() {
	a.suppress = true
	defer func() { a.suppress = false }()
	a.toolStop = nil
	a.netStop = nil
	a.expires = time.Time{}
	a.showPrompt(nil, "")
	a.discardProposal()
	a.toolHistory = ""
	a.toolFolder = ""
	editSet(a.get("pairCode"), "")
	editSet(a.get("secret"), "")
	editSet(a.get("line"), "pwd")
	closeFolders(a.folders)
	a.folders = nil
	clear(a.excluded)
	p, u := a.cfg.find(a.cfg.Active)
	a.missing = false
	var problem string
	for _, d := range p.Folders {
		canonical, e := filepath.EvalSymlinks(d.Path)
		if e != nil || canonical != d.Path {
			problem = d.Path
			break
		}
		r, e := os.OpenRoot(d.Path)
		if e != nil {
			problem = d.Path
			break
		}
		a.folders = append(a.folders, notes.Folder{Root: r, External: d.External, MediaOnly: u.Policy.Folders[d.Path].MediaOnly})
	}
	if problem != "" {
		a.missing = true
		closeFolders(a.folders)
		a.folders = nil
	}
	a.changePrimary()
	for _, d := range a.folders {
		r := u.Policy.Folders[d.Root.Name()]
		if r.Receive {
			a.receivers[d.Root] = true
		}
		if r.Exclude {
			a.excluded[d.Root] = true
		}
	}
	v := u.Policy
	for _, sw := range []struct {
		k string
		v bool
	}{{"projectMode", v.Project}, {"buildMode", v.Build}, {"projectPrograms", v.Programs}, {"folderMedia", v.Media}, {"externalMode", v.External}, {"allowAdmin", v.Admin}} {
		setCheck(a.get(sw.k), flag(sw.v))
	}
	a.renderRoots(0)
	a.page("tools")
	a.lastTree = ""
	a.label("peerTitle", u.Name)
	windowTitle(a.window, p.Name+"  /  "+u.Name+"  ·  Shadow Agent")
	editSet(a.get("pairCode"), a.codes[u.ID])
	a.poll()
	if problem != "" {
		a.status("找不到目录 "+problem+"。请恢复目录，或在管理项目中清除失效目录。", true)
	} else if a.root == nil {
		a.info("请添加当前项目的主目录")
	} else {
		a.info(p.Name + "  /  " + u.Name + "   ·   已恢复项目配置")
	}
}
func (a *app) canSwitch() bool {
	if a.dialog != 0 || a.selecting || a.cmdStop != nil || a.checking {
		a.status("请先完成本机操作", true)
		return false
	}
	return a.mayChange() && a.flush()
}
func (a *app) switchTo(id string) {
	if id == a.cfg.Active || id == "" {
		return
	}
	if !a.canSwitch() {
		a.lastTree = ""
		return
	}
	c := cloneConfig(a.cfg)
	c.Active = id
	old := a.cfg.Active
	if e := a.commit(c, "", false); e != nil {
		a.failure(e)
		return
	}
	a.codes[old] = editText(a.get("pairCode"))
	a.activate()
}
func (a *app) newFromPaths(paths []string, external int) {
	var roots []notes.Folder
	defer func() { closeFolders(roots) }()
	var specs []FolderSpec
	for i, path := range paths {
		if path == "" || path == "--external" {
			a.status("请选择有效目录", true)
			return
		}
		full, e := filepath.Abs(path)
		if e == nil {
			full, e = filepath.EvalSymlinks(full)
		}
		if e != nil {
			a.failure(e)
			return
		}
		r, e := os.OpenRoot(full)
		if e != nil {
			a.failure(e)
			return
		}
		outside := i >= external
		roots = append(roots, notes.Folder{Root: r, External: outside})
		if outside {
			if e := notes.CheckExternal(r); e != nil {
				a.failure(e)
				return
			}
		}
		specs = append(specs, FolderSpec{full, outside})
	}
	if e := notes.ValidateFolders(roots); e != nil {
		a.failure(e)
		return
	}
	if slices.Equal(a.project().Folders, specs) {
		return
	}
	c := cloneConfig(a.cfg)
	for _, project := range c.Projects {
		if slices.Equal(project.Folders, specs) {
			a.switchTo(project.Agents[0].ID)
			return
		}
	}
	path := specs[0].Path
	name := filepath.Base(filepath.Clean(path))
	if !validName(name) {
		name = "工作区"
	}
	b := name
	for i := 2; slices.ContainsFunc(c.Projects, func(p Project) bool { return p.Name == name }); i++ {
		name = fmt.Sprintf("%s %d", b, i)
	}
	u := newAgent("Agent 1")
	c.Active = u.ID
	if len(c.Projects) == 1 && len(c.Projects[0].Folders) == 0 && len(c.Projects[0].Agents) == 1 && c.Projects[0].Name == "我的项目" {
		c.Projects = nil
	}
	c.Projects = append(c.Projects, Project{Name: name, Folders: specs, Agents: []Agent{u}})
	if e := a.commit(c, "", false); e != nil {
		a.failure(e)
		return
	}
	a.activate()
}
func (a *app) renderTree() {
	key := a.cfg.Active
	live := 0
	for _, p := range a.cfg.Projects {
		key += p.Name
		for _, u := range p.Agents {
			st := a.view.States[u.ID]
			key += u.ID + u.Name + st.Status
			if st.Prompt != nil {
				key += "!"
			}
			if st.Live {
				live++
			}
		}
	}
	if key == a.lastTree {
		return
	}
	a.lastTree = key
	a.label("onlineCount", fmt.Sprintf("活动连接   %d", live))
	tree := a.get("tree")
	for w := firstChild(tree); w != 0; w = firstChild(tree) {
		listRemove(tree, w)
	}
	a.treeIDs = nil
	selected := 0
	appendRow := func(text, id, cl string) {
		row := newLabel(text)
		align(row, 0)
		chars(row, 18)
		ellipsize(row, 3)
		addClass(row, cl)
		listAppend(tree, row)
		a.treeIDs = append(a.treeIDs, id)
	}
	for _, p := range a.cfg.Projects {
		appendRow("▾  "+p.Name, p.Agents[0].ID, "projectRow")
		for _, u := range p.Agents {
			if u.ID == a.cfg.Active {
				selected = len(a.treeIDs)
			}
			st := a.view.States[u.ID]
			mark, cl := "○", "peerRow"
			if st.Live {
				mark, cl = "●", "liveRow"
			}
			if st.Prompt != nil || st.Failure != "" {
				mark, cl = "!", "noticeRow"
			}
			appendRow("    "+mark+"   "+u.Name, u.ID, cl)
		}
	}
	selectRow(tree, rowAt(tree, int32(selected)))
}
func (a *app) poll() {
	var v View
	if e := a.client.Call("Hub.View", a.cfg.Active, &v); e != nil {
		if !a.dirty() {
			a.cancel()
			mainQuit(a.loop)
		} else {
			a.status("后台已退出，请保存当前文件后关窗。", true)
		}
		return
	}
	if a.focusInit && a.focusSeq != v.Focus {
		present(a.window)
	}
	a.focusInit = true
	a.focusSeq = v.Focus
	old := a.view.States[a.cfg.Active]
	a.view = v
	a.appearance()
	tray := v.Tray
	if v.Version != desk.Version {
		tray = "后台 " + v.Version + " · 从托盘退出并重新打开以更新"
	}
	a.label("trayHint", tray)
	hint := "本机口令 PROBE_KEY（连接成功后保存）"
	if !a.cfg.Preferences.Remember {
		hint = "本次使用 PROBE_KEY，不保存"
	}
	if v.HasKey {
		hint = "已保存本机口令，留空直接连接"
	}
	for _, id := range []string{"secret", "toolsKey"} {
		setPlaceholder(a.get(id), hint)
	}
	a.renderTree()
	cur := v.States[a.cfg.Active]
	host := a.cfg.Preferences.Relay
	if cur.Live {
		host = cur.Relay
	}
	if host == "" {
		host = "请在设置中填写中继地址"
	}
	a.label("relayLabel", host)
	a.label("diagnosticRelay", host)
	a.toolStop = nil
	a.netStop = nil
	id := a.cfg.Active
	stop := func() {
		var n int
		if e := a.client.Call("Hub.Stop", id, &n); e != nil {
			a.failure(e)
		}
	}
	if cur.Live {
		if cur.Diagnostic {
			a.netStop = stop
		} else {
			a.toolStop = stop
		}
		addClass(a.get("chip"), "online")
	} else {
		removeClass(a.get("chip"), "online")
	}
	if old.Live && !cur.Live {
		if editText(a.get("pairCode")) == "" {
			a.label("pairFingerprint", "等待配对码")
		}
		a.discardProposal()
		a.clearMedia()
		a.clearSnapshot()
		if a.checked("projectMode") {
			a.label("snapshotName", a.projectSummary())
		}
	}
	text := cur.Status
	if text == "" {
		text = "未连接"
	}
	a.label("chip", text)
	if cur.Fingerprint != "" && cur.Live {
		a.label("pairFingerprint", cur.Fingerprint)
	}
	if cur.Status != "" {
		if cur.Diagnostic {
			a.label("round", fmt.Sprintf("%d / 10", cur.Count))
			a.label("network", cur.Status)
		} else {
			a.label("toolsState", text+"  ·  "+cur.Fingerprint)
			a.label("toolsCount", fmt.Sprintf("已完成 %d 项", cur.Count))
			a.toolFolder = cur.Folder
		}
		if cur.Log != a.toolHistory {
			a.toolHistory = cur.Log
			setBuffer(a.get("toolLog"), cur.Log)
		}
		if cur.Failure != "" && old.Failure != cur.Failure {
			a.status(cur.Failure, true)
		}
	}
	a.showPrompt(cur.Prompt, cur.Fingerprint)
	a.controls()
}
func (a *app) authorize(diagnostic bool) {
	if a.cfg.Preferences.Relay == "" {
		a.fillPrefs(a.cfg.Preferences)
		present(a.get("settings"))
		focus(a.get("relay"))
		return
	}
	if a.root == nil || a.missing || a.selecting || a.checking || a.netStop != nil || a.toolStop != nil || !a.flush() {
		return
	}
	if a.checked("projectMode") && (a.dirty() || a.cmdStop != nil) {
		a.status("请先保存编辑并停止本机命令", true)
		return
	}
	field := "toolsKey"
	if diagnostic {
		field = "secret"
	}
	req := StartRequest{ID: a.cfg.Active, Diagnostic: diagnostic, Code: editText(a.get("pairCode")), Key: strings.TrimSpace(editText(a.get(field)))}
	if !diagnostic {
		if a.shared != nil {
			req.Document = Selection{a.doc.Name, a.shared.Digest()}
		}
		for _, m := range a.media {
			req.Media = append(req.Media, Selection{m.LocalPath(), m.Digest})
		}
	}
	var state State
	if e := a.client.Call("Hub.Start", req, &state); e != nil {
		a.failure(e)
		return
	}
	editSet(a.get(field), "")
	if !diagnostic {
		editSet(a.get("pairCode"), "")
		delete(a.codes, a.cfg.Active)
		a.shared = nil
		a.clearMedia()
		setBuffer(a.get("toolLog"), "正在建立独立连接…")
	}
	a.poll()
	a.info("后台正在连接，关闭管理窗口不会断开会话。")
}
func (a *app) setupStudio() {
	for _, id := range []string{"projectMode", "buildMode", "folderMedia", "projectPrograms", "externalMode", "allowAdmin"} {
		on(a.get(id), "toggled", a.mark)
	}
	signalConnect(a.get("tree"), "row-activated", purego.NewCallback(func(_, row, _ uintptr) uintptr {
		i := int(rowIndex(row))
		if i >= 0 && i < len(a.treeIDs) {
			id := a.treeIDs[i]
			a.post(func() { a.switchTo(id); a.lastTree = "" })
		}
		return 0
	}), 0, 0, 0)
	for _, id := range []string{"newProject", "newAgent", "manageAgent"} {
		a.click(id, func() {
			if a.canSwitch() {
				a.openEditor(id)
			}
		})
	}
	a.click("cancelProfile", func() { visible(a.get("profileEditor"), 0) })
	for _, id := range []string{"saveProfile", "removeAgent", "removeProject", "dropMissing"} {
		a.click(id, func() { a.editProfile(id) })
	}
	a.setupSettings()
}
func (a *app) openEditor(mode string) {
	a.editMode = mode
	edit := mode == "manageAgent"
	p := a.project()
	a.label("profileError", "")
	setCheck(a.get("confirmRemove"), 0)
	a.label("editTitle", map[string]string{"newProject": "新建项目", "newAgent": "添加 Agent", "manageAgent": "管理项目与 Agent"}[mode])
	editSet(a.get("projectName"), p.Name)
	sensitive(a.get("projectName"), flag(mode != "newAgent"))
	editSet(a.get("agentName"), a.agent().Name)
	if !edit {
		editSet(a.get("agentName"), fmt.Sprintf("Agent %d", len(p.Agents)+1))
	}
	if mode == "newProject" {
		editSet(a.get("projectName"), "")
		editSet(a.get("agentName"), "Agent 1")
	}
	visible(a.get("dropMissing"), flag(edit && a.missing))
	visible(a.get("confirmRemove"), flag(edit))
	visible(a.get("removeProject"), flag(edit))
	visible(a.get("removeAgent"), flag(edit))
	sensitive(a.get("removeProject"), flag(len(a.cfg.Projects) > 1 && !a.projectLive()))
	sensitive(a.get("removeAgent"), flag(len(p.Agents) > 1 && !a.view.States[a.cfg.Active].Live))
	present(a.get("profileEditor"))
}
func (a *app) editProfile(action string) {
	c := cloneConfig(a.cfg)
	p, u := c.find(c.Active)
	if action != "saveProfile" && !a.checked("confirmRemove") {
		a.label("profileError", "请先勾选确认移除。")
		return
	}
	project, agent := strings.TrimSpace(editText(a.get("projectName"))), strings.TrimSpace(editText(a.get("agentName")))
	switch action {
	case "removeProject":
		if len(c.Projects) <= 1 || a.projectLive() {
			return
		}
		old := p.Name
		c.Projects = slices.DeleteFunc(c.Projects, func(x Project) bool { return x.Name == old })
		c.Active = c.Projects[0].Agents[0].ID
	case "removeAgent":
		if len(p.Agents) <= 1 || a.view.States[c.Active].Live {
			return
		}
		p.Agents = slices.DeleteFunc(p.Agents, func(x Agent) bool { return x.ID == c.Active })
		c.Active = p.Agents[0].ID
	case "dropMissing":
		if a.projectLive() {
			a.label("profileError", "请先断开该项目下所有连接")
			return
		}
		p.Folders = slices.DeleteFunc(p.Folders, func(d FolderSpec) bool { t, e := filepath.EvalSymlinks(d.Path); return e != nil || t != d.Path })
		if len(p.Folders) > 0 && p.Folders[0].External {
			p.Folders = nil
		}
		for i := range p.Agents {
			p.Agents[i].Policy = Permissions{}
		}
	default:
		switch a.editMode {
		case "newProject":
			x := newAgent(agent)
			c.Projects = append(c.Projects, Project{Name: project, Agents: []Agent{x}})
			c.Active = x.ID
		case "newAgent":
			x := newAgent(agent)
			p.Agents = append(p.Agents, x)
			c.Active = x.ID
		default:
			p.Name = project
			u.Name = agent
		}
	}
	if e := a.commit(c, "", false); e != nil {
		a.label("profileError", e.Error())
		return
	}
	visible(a.get("profileEditor"), 0)
	a.activate()
}
