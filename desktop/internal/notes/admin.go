package notes

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

// The device constructs the complete action. No remote text, environment,
// executable, worktree path or user-supplied parameter enters pkexec.
type AdminAction struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Effect  string `json:"effect"`
	command string
}

func (a AdminAction) Command() string { return a.command }

var adminCatalog = []AdminAction{
	{"verify-admin", "验证管理员授权", "仅检查管理员进程的有效用户编号，不修改系统。", "/usr/bin/id -u"},
	{"flush-dns", "清空 DNS 缓存", "清空 systemd-resolved 的本机缓存。后续查询将重新解析。", "/usr/bin/resolvectl flush-caches"},
	{"enable-ntp", "启用自动校时", "启用网络时间同步，系统时间可能发生变化。", "/usr/bin/timedatectl set-ntp true"},
	{"restart-resolver", "重启 DNS 解析服务", "重启 systemd-resolved，域名解析可能短暂中断。", "/usr/bin/systemctl --no-pager restart systemd-resolved.service"},
	{"restart-timesync", "重启时间同步服务", "重启 systemd-timesyncd，系统可能重新校时。", "/usr/bin/systemctl --no-pager restart systemd-timesyncd.service"},
	{"restart-bluetooth", "重启蓝牙服务", "蓝牙设备会断开，可能包括键盘、鼠标和耳机。", "/usr/bin/systemctl --no-pager restart bluetooth.service"},
	{"restart-printing", "重启打印服务", "重启 CUPS，可能中断正在进行的打印任务。", "/usr/bin/systemctl --no-pager restart cups.service"},
	{"sync-journal", "同步系统日志", "请求 journald 将尚未落盘的日志写入存储。不会向远端发送日志正文。", "/usr/bin/journalctl --sync"},
	{"kernel-warnings", "检查内核告警", "在本机统计内核告警、错误和严重事件。仅返回分类计数，不发送原始日志。", "/usr/bin/dmesg --kernel --level=emerg,alert,crit,err,warn --color=never --notime"},
}

func adminLookup(id string) (AdminAction, bool) {
	for _, a := range adminCatalog {
		if id == a.ID {
			return a, true
		}
	}
	return AdminAction{}, false
}
func (a Action) validAdmin() bool {
	if a.Base != "" || a.More || a.Offset != 0 || !isHex(a.File, 16) {
		return false
	}
	if a.Preset == "propose" {
		_, ok := ParseProposal(a.Text)
		return ok
	}
	if a.Text != "" {
		return false
	}
	if a.Preset == "status" || a.Preset == "cancel" {
		return true
	}
	_, ok := adminLookup(a.Preset)
	return ok
}

type AdminReview func(ctx context.Context, requestID string, action AdminAction) bool
type adminGrant struct {
	review AdminReview
	notify func(string)
	check  func(AdminAction) string
	run    func(context.Context, AdminAction) adminResult
}
type adminKey struct{}

func WithAdminRequests(ctx context.Context, review AdminReview, notify func(string)) context.Context {
	return context.WithValue(ctx, adminKey{}, adminGrant{review, notify, adminCheck, runAdmin})
}

type adminResult struct {
	State     string         `json:"state"`
	Reason    string         `json:"reason,omitempty"`
	Counts    map[string]int `json:"counts,omitempty"`
	Truncated bool           `json:"truncated,omitempty"`
}
type adminReport struct {
	Digest  string `json:"digest,omitempty"`
	Request string `json:"request"`
	Action  string `json:"action"`
	adminResult
}
type adminSession struct {
	preview ProposalReview
	mu      sync.Mutex
	grant   adminGrant
	history map[string]adminReport
	pending string
	cancel  context.CancelFunc
	done    chan struct{}
}

func newAdmin(ctx context.Context) *adminSession {
	g, ok := ctx.Value(adminKey{}).(adminGrant)
	if !ok || g.review == nil || runtime.GOOS != "linux" {
		return nil
	}
	preview, _ := ctx.Value(proposalKey{}).(ProposalReview)
	return &adminSession{preview: preview, grant: g, history: map[string]adminReport{}}
}
func (d *adminSession) close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	done := d.done
	if d.cancel != nil {
		d.cancel()
	}
	d.mu.Unlock()
	if done != nil {
		<-done
	}
}
func (d *adminSession) catalog() []AdminAction {
	available := []AdminAction{}
	if d != nil {
		for _, a := range adminCatalog {
			if d.grant.check(a) == "" {
				available = append(available, a)
			}
		}
	}
	return available
}
func adminReceipt(r adminReport) Outcome {
	raw, _ := json.Marshal(r)
	return Outcome{Code: "ok", Exit: -1, Output: string(raw), Rev: sum(string(raw))}
}
func (d *adminSession) handle(ctx context.Context, a Action) Outcome {
	if d == nil || a.Tool != "admin" || !a.validAdmin() {
		return fail("denied")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	id := a.File
	if r, ok := d.history[id]; ok {
		if a.Preset == "propose" && r.Digest != sum(a.Text) {
			return fail("conflict")
		}
		if a.Preset == "cancel" && id == d.pending {
			d.cancel()
		}
		if a.Preset != "cancel" && a.Preset != "status" && a.Preset != r.Action {
			return fail("conflict")
		}
		return adminReceipt(r)
	}
	if a.Preset == "cancel" || a.Preset == "status" {
		return fail("not_shared")
	}
	if d.pending != "" {
		return fail("conflict")
	}
	if a.Preset == "propose" {
		if d.preview == nil {
			return fail("denied")
		}
		proposal, ok := ParseProposal(a.Text)
		if !ok {
			return fail("denied")
		}
		r := adminReport{Request: id, Action: a.Preset, Digest: sum(a.Text), adminResult: adminResult{State: "review"}}
		task, cancel, done := d.begin(ctx, r)
		go d.reviewProposal(task, cancel, done, id, proposal)
		return adminReceipt(r)
	}
	op, _ := adminLookup(a.Preset)
	r := adminReport{Request: id, Action: op.ID, adminResult: adminResult{State: "review"}}
	if reason := d.grant.check(op); reason != "" {
		r.adminResult = adminResult{State: "unavailable", Reason: reason}
		d.history[id] = r
		return adminReceipt(r)
	}
	task, cancel, done := d.begin(ctx, r)
	go d.execute(task, cancel, done, id, op)
	return adminReceipt(r)
}

// Caller holds d.mu. One outstanding review per session, irrespective of kind.
func (d *adminSession) begin(ctx context.Context, r adminReport) (context.Context, context.CancelFunc, chan struct{}) {
	task, cancel := context.WithTimeout(ctx, 2*time.Minute)
	d.history[r.Request] = r
	d.pending = r.Request
	d.done = make(chan struct{})
	d.cancel = cancel
	return task, cancel, d.done
}
func (d *adminSession) execute(ctx context.Context, cancel context.CancelFunc, done chan struct{}, id string, op AdminAction) {
	defer close(done)
	defer cancel()
	accepted := d.grant.review(ctx, id, op)
	result := adminResult{State: "declined"}
	if ctx.Err() != nil {
		result.State = "cancelled"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			result.State = "expired"
		}
	} else if accepted {
		d.mu.Lock()
		r := d.history[id]
		r.State = "authorizing"
		d.history[id] = r
		d.mu.Unlock()
		result = d.grant.run(ctx, op)
	}
	d.finish(id, op.Title, result)
}
func (d *adminSession) finish(id, title string, result adminResult) {
	if d.grant.notify != nil {
		d.grant.notify(title + " · " + id[:8] + " · " + result.State)
	}
	d.mu.Lock()
	r := d.history[id]
	r.adminResult = result
	d.history[id] = r
	d.pending = ""
	d.mu.Unlock()
}
func adminCheck(op AdminAction) string {
	if runtime.GOOS != "linux" {
		return "unsupported"
	}
	for i, name := range []string{"/usr/bin/pkexec", strings.Fields(op.command)[0]} {
		st, e := os.Stat(name)
		if e != nil || !adminOwner(st) || !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 || st.Mode().Perm()&0022 != 0 {
			if i == 0 {
				return "pkexec_unavailable"
			}
			return "program_unavailable"
		}
	}
	return ""
}

type adminBuffer struct {
	data      []byte
	truncated bool
}

func (b *adminBuffer) Write(p []byte) (int, error) {
	n := min(len(p), (1<<20)-len(b.data))
	b.data = append(b.data, p[:n]...)
	b.truncated = b.truncated || n < len(p)
	return len(p), nil
}
func runAdmin(ctx context.Context, op AdminAction) adminResult {
	fixed, ok := adminLookup(op.ID)
	if !ok || fixed != op {
		return adminResult{State: "failed", Reason: "unknown_action"}
	}
	if ctx.Err() != nil {
		return adminResult{State: "cancelled"}
	}
	if reason := adminCheck(op); reason != "" {
		return adminResult{State: "unavailable", Reason: reason}
	}
	args := append([]string{"--disable-internal-agent"}, strings.Fields(fixed.command)...)
	cmd := exec.CommandContext(ctx, "/usr/bin/pkexec", args...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin", "LANG=C", "LC_ALL=C"}
	cmd.WaitDelay = 2 * time.Second
	var buf adminBuffer
	cmd.Stdout = &buf
	err := cmd.Run()
	if ctx.Err() != nil {
		return adminResult{State: "unconfirmed", Reason: "interrupted_after_launch"}
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			switch exit.ExitCode() {
			case 126:
				return adminResult{State: "declined", Reason: "polkit_dismissed"}
			case 127:
				return adminResult{State: "denied", Reason: "polkit_denied_or_unavailable"}
			}
		}
		return adminResult{State: "failed", Reason: "command_failed"}
	}
	return adminOutput(op.ID, &buf)
}
func adminOutput(action string, b *adminBuffer) adminResult {
	result := adminResult{State: "completed"}
	if action == "verify-admin" && strings.TrimSpace(string(b.data)) != "0" {
		return adminResult{State: "failed", Reason: "not_root"}
	}
	if action != "kernel-warnings" {
		return result
	}
	result.Truncated = b.truncated
	result.Counts = map[string]int{}
	for _, line := range strings.Split(strings.ToLower(string(b.data)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		label := "other"
		switch {
		case strings.Contains(line, "oom-kill") || strings.Contains(line, "out of memory"):
			label = "memory"
		case strings.Contains(line, "gpu") || strings.Contains(line, "i915") || strings.Contains(line, "drm") || strings.Contains(line, "nvrm"):
			label = "graphics"
		case strings.Contains(line, "nvme") || strings.Contains(line, "i/o error") || strings.Contains(line, "ext4") || strings.Contains(line, "btrfs"):
			label = "storage"
		case strings.Contains(line, "wifi") || strings.Contains(line, "wlan") || strings.Contains(line, "ethernet"):
			label = "network"
		case strings.Contains(line, "thermal") || strings.Contains(line, "temperature"):
			label = "thermal"
		case strings.Contains(line, "usb"):
			label = "usb"
		case strings.Contains(line, "firmware"):
			label = "firmware"
		}
		result.Counts[label]++
	}
	return result
}
