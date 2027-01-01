package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/ebitengine/purego"
	"net/rpc"
	"os"
	"path/filepath"
	"runtime"
	"shadow.local/agent/internal/desk"
	"shadow.local/agent/internal/diagnostic"
	"shadow.local/agent/internal/notes"
	"slices"
	"strings"
	"sync"
	"time"
)

type app struct {
	adminPending                 *Review
	client                       *rpc.Client
	cfg                          Config
	view                         View
	suppress, changed, missing   bool
	excluded                     map[*os.Root]bool
	nextPoll                     time.Time
	lastTree, editMode, themeKey string
	treeIDs                      []string
	codes                        map[string]string
	css                          widget
	focusSeq                     uint64
	focusInit                    bool

	imported                      bool
	originalLine                  string
	choosingExternal              bool
	receivers                     map[*os.Root]bool
	folders                       []notes.Folder
	media                         []*notes.Media
	builder, loop, window, dialog widget
	folderCB                      uintptr
	queue                         chan func()
	jobs                          sync.WaitGroup
	ctx                           context.Context
	cancel                        context.CancelFunc
	root                          *os.Root
	dir                           string
	names                         []string
	doc                           desk.Document
	toolStop, netStop, cmdStop    context.CancelFunc
	checking                      bool
	shared                        *notes.Snapshot
	large, selecting              bool
	toolFolder, toolHistory       string
	expires                       time.Time
}

func (a *app) get(id string) widget {
	w := builderGet(a.builder, id)
	if w == 0 {
		panic("Missing widget " + id)
	}
	return w
}
func (a *app) label(id, v string)         { labelText(a.get(id), strings.ToValidUTF8(v, "�")) }
func (a *app) click(id string, cb func()) { on(a.get(id), "clicked", cb) }
func (a *app) status(s string, bad bool) {
	w := a.get("foot")
	if bad {
		addClass(w, "error")
	} else {
		removeClass(w, "error")
	}
	a.label("foot", strings.ReplaceAll(s, "\n", " "))
}
func (a *app) info(s string)   { a.status(s, false) }
func (a *app) failure(e error) { a.status(e.Error(), true) }
func (a *app) post(f func()) {
	select {
	case a.queue <- f:
	case <-a.ctx.Done():
	}
}
func (a *app) background(fn func()) {
	a.jobs.Add(1)
	go func() { defer a.jobs.Done(); fn() }()
}
func (a *app) dirty() bool { return modified(viewBuffer(a.get("editor"))) != 0 }
func (a *app) mayChange() bool {
	if !a.dirty() {
		return true
	}
	a.page("files")
	a.status("有未保存的修改。请保存，或点击右侧按钮放弃修改。", true)
	visible(a.get("discard"), 1)
	return false
}
func (a *app) page(id string) {
	stackShow(a.get("stack"), id)
	for _, n := range []string{"tools", "home", "files", "run"} {
		w := a.get("nav" + n)
		if n == id {
			addClass(w, "active")
		} else {
			removeClass(w, "active")
		}
	}
}
func (a *app) controls() {
	hasFolder := a.root != nil
	running := a.cmdStop != nil
	online := a.netStop != nil || a.toolStop != nil
	a.toolsControls()
	a.rootControls()
	sensitive(a.get("choose"), flag(a.canEditRoots()))
	for _, name := range []string{"items", "refresh", "read", "name", "line"} {
		sensitive(a.get(name), flag(hasFolder))
	}
	sensitive(a.get("up"), flag(hasFolder && a.dir != "."))
	for _, name := range []string{"editor", "save", "reset"} {
		sensitive(a.get(name), flag(a.doc.Name != "" && !a.large))
	}
	sensitive(a.get("start"), flag(hasFolder && !running))
	sensitive(a.get("localAdmin"), flag(runtime.GOOS == "linux" && hasFolder && !running))
	sensitive(a.get("test"), flag(hasFolder && !online && !a.checking && !a.selecting))
	sensitive(a.get("connect"), flag(hasFolder && !online && !a.checking && !a.selecting))
	sensitive(a.get("secret"), flag(!online))
	visible(a.get("connect"), flag(!online))
	visible(a.get("disconnect"), flag(a.netStop != nil))
	visible(a.get("start"), flag(!running))
	visible(a.get("stop"), flag(running))
}
func (a *app) changePrimary() {
	setCheck(a.get("localAdmin"), 0)
	a.root = nil
	path := "尚未选择工作目录"
	if len(a.folders) > 0 {
		a.root = a.folders[0].Root
		path = a.root.Name()
	}
	a.resetTools()
	a.label("path", path)
	a.doc = desk.Document{}
	a.large = false
	a.dir = "."
	a.label("filename", "请选择文件或输入新路径")
	editSet(a.get("name"), "")
	setBuffer(a.get("editor"), "")
	setBuffer(a.get("output"), "")
	a.label("exit", "尚未运行")
	a.resetSteps()
	a.label("network", "等待开启")
	a.label("round", "0 / 10")
	if a.root != nil {
		a.info("工作目录已就绪")
		a.refresh(".")
	} else {
		a.info("请添加工作目录")
		list := a.get("items")
		for w := firstChild(list); w != 0; w = firstChild(list) {
			listRemove(list, w)
		}
		a.names = nil
		a.label("location", ".")
	}
	a.controls()
}
func (a *app) refresh(dir string) {
	if a.root == nil {
		return
	}
	list := a.get("items")
	for w := firstChild(list); w != 0; w = firstChild(list) {
		listRemove(list, w)
	}
	a.names = nil
	a.dir = dir
	a.label("location", dir)
	sensitive(a.get("up"), flag(dir != "."))
	items, e := desk.List(a.root, dir)
	if e != nil {
		a.failure(e)
		return
	}
	if len(items) > 300 {
		items = items[:300]
		a.info("仅显示前 300 项，其余文件可输入相对路径打开")
	}
	a.names = items
	for _, name := range items {
		l := newLabel(name)
		ellipsize(l, 2)
		chars(l, 14)
		align(l, 0)
		listAppend(list, l)
	}
}
func (a *app) read(name string) {
	if a.root == nil || a.selecting || !a.mayChange() {
		return
	}
	d, e := desk.Read(a.root, name)
	if e != nil && !errors.Is(e, desk.ErrPreview) {
		a.failure(e)
		return
	}
	if a.shared != nil {
		a.clearSnapshot()
	}
	a.doc = d
	editSet(a.get("name"), d.Name)
	a.label("filename", d.Name)
	a.large = errors.Is(e, desk.ErrPreview)
	if a.large {
		setBuffer(a.get("editor"), "大文件模式\n\n文件超过编辑器的 1 MiB 预览范围。\n\n点「共享副本」可选择完整的 UTF-8 文本。下一次授权后，Work 可按块读取副本。")
		a.info("已选择大文件。请核对文件名，确认后再共享。")
		a.controls()
		return
	}
	setBuffer(a.get("editor"), d.Body)
	if d.Exists {
		a.info(fmt.Sprintf("已读取 %d 字节", len(d.Body)))
	} else {
		a.info("新文件，保存后才会写入磁盘")
	}
	a.controls()
}
func (a *app) save() {
	if a.doc.Name == "" || a.root == nil || a.large || a.selecting {
		return
	}
	name := editText(a.get("name"))
	old := a.doc
	if name != a.doc.Name {
		other, e := desk.Read(a.root, name)
		if e != nil {
			a.failure(e)
			return
		}
		if other.Exists {
			a.status("另存目标已存在，请改用新的文件名", true)
			return
		}
		old = other
	}
	body := getBuffer(a.get("editor"))
	d, e := desk.Save(a.root, old, body)
	if e != nil {
		a.failure(e)
		return
	}
	if a.shared != nil {
		a.clearSnapshot()
	}
	a.doc = d
	editSet(a.get("name"), d.Name)
	a.label("filename", d.Name)
	setModified(viewBuffer(a.get("editor")), 0)
	visible(a.get("discard"), 0)
	a.info(fmt.Sprintf("已保存 %d 字节到 %s", len(body), d.Name))
	a.refresh(filepath.Dir(d.Name))
	a.controls()
}
func (a *app) discard() {
	setBuffer(a.get("editor"), a.doc.Body)
	editSet(a.get("name"), a.doc.Name)
	visible(a.get("discard"), 0)
	a.info("已还原至上次读取或保存时的内容")
}
func (a *app) command() {
	if a.root == nil || a.cmdStop != nil {
		return
	}
	args, e := desk.Parse(editText(a.get("line")))
	if e != nil {
		a.failure(e)
		return
	}
	dir := a.root.Name()
	admin := checkActive(a.get("localAdmin")) != 0
	if admin {
		setCheck(a.get("localAdmin"), 0)
		args, e = desk.LocalPolkit(args)
		if e != nil {
			a.failure(e)
			return
		}
		dir = "/"
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.cmdStop = cancel
	a.discardProposal()
	a.controls()
	setBuffer(a.get("output"), "")
	a.label("exit", "正在运行…")
	if admin {
		a.info("请在本机 polkit 窗口核对管理员操作")
	} else {
		a.info("程序由你在本机启动")
	}
	a.background(func() {
		defer cancel()
		begin := time.Now()
		r := desk.Run(ctx, dir, args)
		took := time.Since(begin)
		a.post(func() {
			a.cmdStop = nil
			a.controls()
			output := r.Text
			if r.Truncated {
				output += "\n… 超出 128 KiB，后续输出已省略。"
			}
			setBuffer(a.get("output"), output)
			note := fmt.Sprintf("退出码 %d    ·    %s", r.Code, took.Round(time.Millisecond))
			if r.Err != nil {
				if admin && r.Code == 126 {
					note = "已取消管理员授权"
				} else if admin && r.Code == 127 {
					note = "授权未通过，请检查 polkit 与桌面认证代理"
				} else if errors.Is(r.Err, context.Canceled) {
					note = "已停止"
				} else if errors.Is(r.Err, context.DeadlineExceeded) {
					note = "运行超过 30 秒，已停止"
				} else {
					note += "    ·    " + r.Err.Error()
				}
			}
			a.label("exit", note)
			if r.Err != nil && !errors.Is(r.Err, context.Canceled) {
				a.status("程序未正常结束，详见运行结果", true)
			} else {
				a.info("本机命令已结束，输出仅保留在此窗口")
			}
		})
	})
}

var stepIDs = []string{"wstep", "rstep", "cstep", "cleanstep"}

func (a *app) resetSteps() {
	for _, id := range stepIDs {
		removeClass(a.get(id), "passed")
		removeClass(a.get(id), "failed")
		a.label(id, "未测试")
	}
}
func (a *app) check(ctx context.Context, root *os.Root) (diagnostic.Receipt, error) {
	return desk.Measure(ctx, root, func(index int, r diagnostic.Receipt) {
		a.post(func() {
			id := stepIDs[index]
			if r.State[index] == diagnostic.Passed {
				addClass(a.get(id), "passed")
				a.label(id, fmt.Sprintf("通过  %d ms", r.MS[index]))
			} else {
				addClass(a.get(id), "failed")
				a.label(id, fmt.Sprintf("失败  %d ms", r.MS[index]))
				for j := index + 1; j < len(stepIDs); j++ {
					a.label(stepIDs[j], "已跳过")
				}
			}
		})
	})
}
func (a *app) selfTest() {
	if a.root == nil || a.checking || a.netStop != nil || a.toolStop != nil {
		return
	}
	root := a.root
	a.resetSteps()
	a.checking = true
	a.controls()
	a.info("正在测试本机工具…")
	a.background(func() {
		_, e := a.check(a.ctx, root)
		a.post(func() {
			a.checking = false
			a.controls()
			if e != nil {
				a.failure(e)
			} else {
				a.info("三项本机自检通过，临时目录已清理")
			}
		})
	})
}
func (a *app) connect() { a.authorize(true) }
func (a *app) wire() {
	for _, n := range []string{"tools", "home", "files", "run"} {
		stackAdd(a.get("stack"), a.get(n), n)
		a.click("nav"+n, func() { a.page(n) })
	}
	a.page("tools")
	a.wireRoots()
	a.wireTools()
	a.wireMedia()
	a.folderCB = purego.NewCallback(func(d uintptr, resp int32, u uintptr) uintptr {
		var paths []string
		if resp == -3 {
			files := chooserFiles(d)
			if files != 0 {
				for i := uint32(0); i < modelCount(files); i++ {
					f := modelItem(files, i)
					if f != 0 {
						paths = append(paths, take(filePath(f)))
						unref(f)
					}
				}
				unref(files)
			}
		}
		nativeDestroy(d)
		unref(d)
		a.dialog = 0
		if len(paths) > 0 {
			if a.addFolders(paths, a.choosingExternal) && len(a.folders) > 1 {
				a.page("roots")
			}
		}
		return 0
	})
	choose := func(external bool) {
		if a.dialog != 0 || !a.mayChange() {
			return
		}
		source := schemaSource()
		var schema widget
		if source != 0 {
			schema = schemaFind(source, "org.gtk.gtk4.Settings.FileChooser", 1)
		}
		if schema == 0 {
			a.status("缺少 GTK 文件选择器配置，可从终端启动并在程序名后传入目录路径", true)
			return
		}
		schemaUnref(schema)
		a.choosingExternal = external
		title := "添加到工作区"
		if external {
			title = "添加外部只读目录"
		}
		d := chooserNew(title, a.window, 2, "添加", "取消")
		a.dialog = d
		setModal(d, 1)
		setMultiple(d, 1)
		signalConnect(d, "response", a.folderCB, 0, 0, 0)
		nativeShow(d)
	}
	a.click("choose", func() { choose(false) })
	a.click("addWorkspace", func() { choose(false) })
	a.click("addExternal", func() { choose(true) })
	a.click("up", func() { a.refresh(filepath.Dir(a.dir)) })
	a.click("refresh", func() { a.refresh(a.dir) })
	signalConnect(a.get("items"), "row-activated", purego.NewCallback(func(list, row, u uintptr) uintptr {
		i := int(rowIndex(row))
		if i < 0 || i >= len(a.names) {
			return 0
		}
		name := a.names[i]
		if strings.HasSuffix(name, "/") {
			a.refresh(filepath.Join(a.dir, name))
		} else {
			a.read(filepath.Join(a.dir, name))
		}
		return 0
	}), 0, 0, 0)
	a.click("read", func() { a.read(editText(a.get("name"))) })
	on(a.get("name"), "activate", func() { a.read(editText(a.get("name"))) })
	a.click("save", a.save)
	a.click("reset", a.discard)
	a.click("discard", a.discard)
	on(a.get("localAdmin"), "toggled", func() {
		on := checkActive(a.get("localAdmin")) != 0
		visible(a.get("adminHint"), flag(on))
		if on {
			buttonLabel(a.get("start"), "授权运行")
		} else {
			buttonLabel(a.get("start"), "运行")
		}
	})
	a.click("start", a.command)
	a.click("stop", func() {
		if a.cmdStop != nil {
			a.cmdStop()
		}
	})
	a.click("test", a.selfTest)
	a.click("connect", a.connect)
	a.click("disconnect", func() {
		if a.netStop != nil {
			a.netStop()
			a.label("network", "正在断开…")
		}
	})
	on(viewBuffer(a.get("editor")), "modified-changed", func() {
		if !a.dirty() {
			visible(a.get("discard"), 0)
		}
	})
	signalConnect(a.window, "close-request", purego.NewCallback(func(w, u uintptr) uintptr {
		if a.mayChange() && a.flush() {
			a.cancel()
			mainQuit(a.loop)
		}
		return 1
	}), 0, 0, 0)
}
func (a *app) tick() uintptr {
	for {
		select {
		case f := <-a.queue:
			f()
		default:
			if !a.suppress && time.Now().After(a.nextPoll) {
				a.nextPoll = time.Now().Add(500 * time.Millisecond)
				if a.changed {
					a.flush()
				}
				a.poll()
			}
			return 1
		}
	}
}
func startGUI(paths []string) error {
	if err := bindGTK(); err != nil {
		return err
	}
	if gtkInit() == 0 {
		return errors.New("无法打开 GTK 图形桌面。可用 --self-test 在终端自检")
	}
	client, lock, err := frontend()
	if err != nil || client == nil {
		return err
	}
	if lock != nil {
		defer lock.Close()
	}
	defer client.Close()
	var current View
	if e := client.Call("Hub.View", "", &current); e != nil {
		return e
	}
	if current.Version != desk.Version {
		return fmt.Errorf("后台版本 %s 与窗口不一致，请在任务结束后从托盘退出再重开", current.Version)
	}
	var settings Settings
	if e := client.Call("Hub.Load", 0, &settings); e != nil {
		return e
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &app{builder: builderNew(layout, -1), loop: mainNew(0, 0), ctx: ctx, cancel: cancel, queue: make(chan func(), 64), dir: ".", client: client, cfg: settings.Config, css: cssNew(), codes: map[string]string{}, excluded: map[*os.Root]bool{}, suppress: true}
	a.window = a.get("window")
	a.wire()
	a.setupStudio()
	a.appearance()
	setCSS(getDisplay(), a.css, 600)
	if !a.cfg.Preferences.Restore {
		a.cfg.Active = a.cfg.Projects[0].Agents[0].ID
	}
	a.activate()
	if settings.Warning != "" {
		a.status(settings.Warning, true)
	}
	if len(paths) > 0 {
		i := 0
		for i < len(paths) && paths[i] != "--external" {
			i++
		}
		if i == 0 {
			a.status("请先指定主目录", true)
		} else {
			if i+1 == len(paths) {
				a.status("请在 --external 后指定外部目录", true)
			} else {
				if i < len(paths) {
					paths = slices.Delete(paths, i, i+1)
				}
				a.newFromPaths(paths, i)
			}
		}
	}
	if runtime.GOOS == "windows" {
		editSet(a.get("line"), "whoami")
	} else {
		editSet(a.get("line"), "pwd")
	}
	focus(a.get("choose"))
	present(a.window)
	timer := timeout(80, purego.NewCallback(func(user uintptr) uintptr { return a.tick() }), 0)
	mainRun(a.loop)
	removeSource(timer)
	a.cancel()
	if a.dialog != 0 {
		nativeDestroy(a.dialog)
		unref(a.dialog)
	}
	windowDestroy(a.get("settings"))
	windowDestroy(a.get("profileEditor"))
	windowDestroy(a.get("adminReview"))
	unref(a.css)
	windowDestroy(a.window)
	unref(a.builder)
	mainRelease(a.loop)
	a.jobs.Wait()
	closeMedia(a.media)
	closeFolders(a.folders)
	return nil
}
