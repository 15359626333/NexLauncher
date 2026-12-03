// Package task 提供轻量任务与进度追踪，供 CLI 轮询和 Web API 推送共用。
package task

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"nexlauncher/config"
)

// Task 是一次后台作业（下载版本、安装加载器、下载 JRE 等）。
type Task struct {
	ID        string     `json:"id"`
	Kind      string     `json:"kind"`
	Title     string     `json:"title"`
	Total     int64      `json:"total"`
	Done      int64      `json:"done"`
	Files     int        `json:"files"`
	FilesDone int        `json:"files_done"`
	Status    string     `json:"status"` // pending | running | done | error
	Error     string     `json:"error,omitempty"`
	Log       []string   `json:"log"`
	Started   time.Time  `json:"started"`
	Finished  *time.Time `json:"finished,omitempty"`

	mu     sync.Mutex
	failN  int32
}

// Manager 保存所有任务。
type Manager struct {
	mu     sync.RWMutex
	tasks  map[string]*Task
	order  []string
}

// NewManager 创建任务管理器。
func NewManager() *Manager { return &Manager{tasks: map[string]*Task{}} }

// Start 登记并开始一个任务，fn 在独立 goroutine 中执行。
func (m *Manager) Start(kind, title string, fn func(*Task) error) *Task {
	t := &Task{ID: config.NewID(), Kind: kind, Title: title, Status: "pending", Started: time.Now()}
	m.mu.Lock()
	m.tasks[t.ID] = t
	m.order = append(m.order, t.ID)
	if len(m.order) > 64 {
		drop := m.order[0]
		m.order = m.order[1:]
		delete(m.tasks, drop)
	}
	m.mu.Unlock()
	go m.run(t, fn)
	return t
}

func (m *Manager) run(t *Task, fn func(*Task) error) {
	t.mu.Lock()
	t.Status = "running"
	t.mu.Unlock()
	err := fn(t)
	now := time.Now()
	t.mu.Lock()
	t.Finished = &now
	if err != nil {
		t.Status = "error"
		t.Error = err.Error()
	} else {
		t.Status = "done"
	}
	t.mu.Unlock()
}

// Get 返回任务快照（深拷贝，可安全序列化）。
func (m *Manager) Get(id string) (*Task, bool) {
	m.mu.RLock()
	t, ok := m.tasks[id]
	m.mu.RUnlock()
	if !ok {
		return nil, false
	}
	return t.Snapshot(), true
}

// List 按时间倒序返回任务快照。
func (m *Manager) List() []*Task {
	m.mu.RLock()
	out := make([]*Task, 0, len(m.order))
	for i := len(m.order) - 1; i >= 0; i-- {
		if t, ok := m.tasks[m.order[i]]; ok {
			out = append(out, t.Snapshot())
		}
	}
	m.mu.RUnlock()
	return out
}

// Snapshot 复制任务的可公开字段。
func (t *Task) Snapshot() *Task {
	t.mu.Lock()
	defer t.mu.Unlock()
	cp := &Task{
		ID:        t.ID,
		Kind:      t.Kind,
		Title:     t.Title,
		Total:     atomic.LoadInt64(&t.Total),
		Done:      atomic.LoadInt64(&t.Done),
		Files:     t.Files,
		FilesDone: t.FilesDone,
		Status:    t.Status,
		Error:     t.Error,
		Started:   t.Started,
		Finished:  t.Finished,
		Log:       append([]string(nil), t.Log...),
	}
	return cp
}

// AddTotal 累加待下载字节总量。
func (t *Task) AddTotal(n int64) { atomic.AddInt64(&t.Total, n) }

// AddDone 累加已完成字节。
func (t *Task) AddDone(n int64) { atomic.AddInt64(&t.Done, n) }

// AddFile 记录一个文件的完成。
func (t *Task) AddFile() {
	t.mu.Lock()
	t.FilesDone++
	t.mu.Unlock()
}

// Fail 记录一次文件失败。
func (t *Task) Fail() { atomic.AddInt32(&t.failN, 1) }

// FailedCount 返回失败文件数。
func (t *Task) FailedCount() int { return int(atomic.LoadInt32(&t.failN)) }

// Logf 追加一行日志（最多保留 400 行）。
func (t *Task) Logf(format string, a ...any) {
	line := time.Now().Format("15:04:05") + " " + fmt.Sprintf(format, a...)
	t.mu.Lock()
	t.Log = append(t.Log, line)
	if len(t.Log) > 400 {
		t.Log = t.Log[len(t.Log)-400:]
	}
	t.mu.Unlock()
}
