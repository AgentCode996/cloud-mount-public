package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// MountIssue is private, local application history. Only a fixed error class,
// a timestamp, and (when safely identified) the relative path/account mapping
// are stored. Raw debug records, URLs, tokens and response bodies never persist.
type MountIssue struct {
	ID       int       `json:"id"`
	At       time.Time `json:"at"`
	Kind     string    `json:"kind"`
	Reason   string    `json:"reason"`
	Remote   string    `json:"remote,omitempty"`
	Drive    string    `json:"drive,omitempty"`
	Path     string    `json:"path,omitempty"`
	Relative string    `json:"relative,omitempty"`
	Reviewed bool      `json:"reviewed"`
}
type MountIssues struct {
	mu       sync.Mutex
	path     string
	next     int
	records  []MountIssue
	writable map[string]Profile
	health   string
}

const mountDeletionKind = "删除未确认"
const mountDeletionGeneric = "远端删除失败或结果不明"

func newMountIssues(config string) *MountIssues {
	m := &MountIssues{writable: map[string]Profile{}}
	if config == "" {
		return m
	}
	m.path = filepath.Join(filepath.Dir(config), "mount-issues.json")
	b, e := readBoundedFile(m.path, 1<<20)
	if os.IsNotExist(e) {
		return m
	}
	if e != nil || json.Unmarshal(b, &m.records) != nil || len(m.records) > 200 {
		m.health = "挂载异常历史无法读取，原文件保留；可写挂载已暂停。"
		m.records = nil
		return m
	}
	seen := map[int]bool{}
	for _, r := range m.records {
		if r.ID < 1 || seen[r.ID] || r.Kind != mountDeletionKind || !validIssueReason(r.Reason) || (r.Remote != "" && !validName(r.Remote)) || !safeIssuePath(r.Path) || !safeIssuePath(r.Relative) {
			m.health = "挂载异常历史格式异常，原文件保留；可写挂载已暂停。"
			m.records = nil
			return m
		}
		seen[r.ID] = true
		if r.ID > m.next {
			m.next = r.ID
		}
	}
	return m
}
func safeIssuePath(s string) bool {
	if s == "" {
		return true
	}
	p, e := normalizeRemotePath(s)
	return e == nil && p == s && len(s) <= 512 && !strings.Contains(s, ":") && !strings.Contains(s, "?") && !strings.Contains(s, "#")
}
func validIssueReason(s string) bool {
	return s == mountDeletionGeneric || s == "服务商限流，删除未确认" || s == "服务商拒绝权限或授权，删除未确认"
}
func (m *MountIssues) setMount(p Profile) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !p.ReadOnly {
		m.writable[p.Drive] = p
	}
}
func (m *MountIssues) dropMount(drive string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.writable, drive)
}
func (m *MountIssues) snapshot() ([]MountIssue, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]MountIssue(nil), m.records...), m.health
}
func (m *MountIssues) blocked() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.health != "" {
		return errors.New(m.health)
	}
	for _, r := range m.records {
		if !r.Reviewed {
			return errors.New("检测到挂载删除未确认。请打开「挂载异常 / 核对」查看并明确核对，暂不安全卸载可写盘或建立新可写盘。")
		}
	}
	return nil
}
func (m *MountIssues) save() error {
	if m.path == "" {
		return nil
	}
	return atomicWriteJSON(m.path, "mount-issues", m.records)
}
func (m *MountIssues) record(relative, reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.health != "" {
		return
	}
	if !safeIssuePath(relative) {
		relative = ""
	}
	if !validIssueReason(reason) {
		reason = mountDeletionGeneric
	}
	if len(m.records) >= 200 {
		// Keep all unreviewed records; remove only the oldest reviewed item.
		pos := -1
		for i, r := range m.records {
			if r.Reviewed {
				pos = i
				break
			}
		}
		if pos < 0 {
			m.health = "待核对挂载异常记录已满，已暂停可写挂载和安全卸载。"
			return
		}
		m.records = append(m.records[:pos], m.records[pos+1:]...)
	}
	m.next++
	r := MountIssue{ID: m.next, At: time.Now(), Kind: mountDeletionKind, Reason: reason, Relative: relative}
	if len(m.writable) == 1 && relative != "" {
		for _, p := range m.writable {
			full := joinCloud(p.Path, relative)
			if safeIssuePath(full) {
				r.Remote = p.Remote
				r.Drive = p.Drive
				r.Path = full
			}
		}
	}
	m.records = append(m.records, r)
	if e := m.save(); e != nil {
		m.health = "挂载异常记录保存失败，已保留内存异常和原历史；请勿强制退出，并先检查本机文件权限。"
	}
}
func (m *MountIssues) review(id int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.health != "" {
		return errors.New(m.health)
	}
	for i := range m.records {
		if m.records[i].ID != id {
			continue
		}
		if m.records[i].Reviewed {
			return nil
		}
		m.records[i].Reviewed = true
		if e := m.save(); e != nil {
			m.records[i].Reviewed = false
			return errors.New("异常核对状态未保存，仍阻挡卸载。")
		}
		return nil
	}
	return errors.New("请选择待核对记录。")
}

// Parse only pinned rclone's specific VFS deletion log messages. No
// general-purpose debug logger is present; non-matching bytes are discarded.
// Strictly bound line buffering, including malformed or huge source records.
type mountIssueWriter struct {
	target   *MountIssues
	mu       sync.Mutex
	buf      []byte
	skipping bool
}

func (w *mountIssueWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(b)
	for len(b) > 0 {
		idx := bytes.IndexByte(b, '\n')
		if idx < 0 {
			idx = len(b)
		}
		if !w.skipping {
			if len(w.buf)+idx > 64<<10 {
				w.buf = nil
				w.skipping = true
			} else {
				w.buf = append(w.buf, b[:idx]...)
			}
		}
		if idx == len(b) {
			break
		}
		if !w.skipping {
			w.parse(w.buf)
		}
		w.buf = w.buf[:0]
		w.skipping = false
		b = b[idx+1:]
	}
	return n, nil
}
func (w *mountIssueWriter) parse(b []byte) {
	if !bytes.Contains(b, []byte("File.Remove")) && !bytes.Contains(b, []byte("Dir.Remove")) {
		return
	}
	var entry struct {
		Msg    string `json:"msg"`
		Object string `json:"object"`
	}
	if json.Unmarshal(b, &entry) != nil {
		return
	}
	msg := entry.Msg
	relative := ""
	switch {
	case strings.HasPrefix(msg, "File.Remove file error:"), strings.HasPrefix(msg, "Ignoring File.Remove file error as uploading:"), strings.HasPrefix(msg, "Dir.Remove failed to remove directory:"):
		if safeIssuePath(entry.Object) {
			relative = entry.Object
		}
	case strings.HasPrefix(msg, "Dir.Remove error:"), strings.HasPrefix(msg, "Dir.Remove dir error:"), strings.HasPrefix(msg, "Dir.Remove failed to set modtime"), strings.HasPrefix(msg, "Dir.RemoveAll failed"), strings.HasPrefix(msg, "Dir.Remove not empty"):
		// Directory parent log references may not identify the exact target.
	default:
		return
	}
	reason := mountDeletionGeneric
	low := strings.ToLower(msg)
	if indicatesThrottle(low) {
		reason = "服务商限流，删除未确认"
	} else if strings.Contains(low, "403") || strings.Contains(low, "401") || strings.Contains(low, "forbidden") || strings.Contains(low, "unauthoriz") {
		reason = "服务商拒绝权限或授权，删除未确认"
	}
	w.target.record(relative, reason)
}
func (r MountIssue) label() string {
	location := r.Relative
	if r.Remote != "" {
		location = r.Remote + ":" + r.Path
	}
	if location == "" {
		location = "目标需人工核对"
	}
	state := "待核对"
	if r.Reviewed {
		state = "已人工核对（非删除成功）"
	}
	return fmt.Sprintf("#%d %s · %s · %s · %s", r.ID, r.At.Local().Format("01-02 15:04:05"), state, r.Reason, location)
}
