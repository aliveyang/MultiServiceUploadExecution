package deployer

import "time"

// 结构化运行事件类型（用于实时树、进度条、隔离日志与历史归档）
const (
	EventRunStarted    = "run_started"
	EventNodeStarted   = "node_started"
	EventStepStarted   = "step_started"
	EventStepProgress  = "step_progress"
	EventStepLog       = "step_log"
	EventStepFinished  = "step_finished"
	EventNodeFinished  = "node_finished"
	EventCanaryWaiting = "canary_waiting"
	EventCanaryResumed = "canary_resumed"
	EventRunFinished   = "run_finished"
)

// 执行状态常量
const (
	StatusPending  = "pending"
	StatusRunning  = "running"
	StatusWaiting  = "waiting"
	StatusOK       = "ok"
	StatusSuccess  = "success"
	StatusFailed   = "failed"
	StatusCanceled = "canceled"
	StatusSkipped  = "skipped"
)

// RunEvent 调度引擎发出的单条结构化事件
type RunEvent struct {
	Type    string `json:"type"`
	Payload any    `json:"payload"`
}

// BackupRecord 单次上传生成的远端备份路径记录
type BackupRecord struct {
	TargetPath string `json:"targetPath"`
	BackupPath string `json:"backupPath"`
	IsDir      bool   `json:"isDir,omitempty"`
}

// StepRecord 节点内单步执行记录
type StepRecord struct {
	StepID     string         `json:"stepId"`
	Name       string         `json:"name"`
	Type       string         `json:"type"`
	Status     string         `json:"status"`
	DurationMs int64          `json:"durationMs,omitempty"`
	Error      string         `json:"error,omitempty"`
	Backups    []BackupRecord `json:"backups,omitempty"`
}

// NodeRecord 执行单元记录（一个任务的本地一次执行，或任务在某台服务器上的执行）
type NodeRecord struct {
	NodeKey      string       `json:"nodeKey"`
	TaskID       string       `json:"taskId"`
	TaskName     string       `json:"taskName"`
	ServerID     string       `json:"serverId,omitempty"`
	ServerName   string       `json:"serverName,omitempty"`
	ServerHost   string       `json:"serverHost,omitempty"`
	StageIndex   int          `json:"stageIndex"`
	IsLocalOnce  bool         `json:"isLocalOnce,omitempty"`
	Status       string       `json:"status"`
	DurationMs   int64        `json:"durationMs,omitempty"`
	FailedStepID string       `json:"failedStepId,omitempty"`
	Error        string       `json:"error,omitempty"`
	Steps        []StepRecord `json:"steps"`
}

// TaskOverrideRecord 单次运行中针对任务的临时覆盖记录（用于重试保留跳过步骤）
type TaskOverrideRecord struct {
	SkipStepIDs []string `json:"skipStepIds,omitempty"`
}

// GitMetadata 本机工作目录 Git 发布溯源元信息
type GitMetadata struct {
	Branch      string `json:"branch,omitempty"`
	Commit      string `json:"commit,omitempty"`
	ShortCommit string `json:"shortCommit,omitempty"`
	Dirty       bool   `json:"dirty,omitempty"`
}

// RunRecord 单次发布的完整结构化记录（用于实时观测与历史回看）
type RunRecord struct {
	ID            string                        `json:"id"`
	EnvID         string                        `json:"envId"`
	EnvName       string                        `json:"envName"`
	Status        string                        `json:"status"`
	Note          string                        `json:"note,omitempty"`
	Trigger       string                        `json:"trigger,omitempty"`    // web | cli | retry | rollback
	Strategy      string                        `json:"strategy,omitempty"`   // parallel | rolling | canary
	RollbackOf    string                        `json:"rollbackOf,omitempty"` // 回滚来源批次 ID
	GitMeta       *GitMetadata                  `json:"gitMeta,omitempty"`
	CanaryPaused  bool                          `json:"canaryPaused,omitempty"`
	CanaryMessage string                        `json:"canaryMessage,omitempty"`
	Start         time.Time                     `json:"start"`
	End           time.Time                     `json:"end,omitempty"`
	DurationMs    int64                         `json:"durationMs,omitempty"`
	TotalNodes    int                           `json:"totalNodes"`
	SuccessNodes  int                           `json:"successNodes"`
	FailedNodes   int                           `json:"failedNodes"`
	Overrides     map[string]TaskOverrideRecord `json:"overrides,omitempty"`
	Nodes         []NodeRecord                  `json:"nodes"`
}

// Clone 返回 RunRecord 的深拷贝副本
func (r *RunRecord) Clone() *RunRecord {
	if r == nil {
		return nil
	}
	cp := *r
	if r.GitMeta != nil {
		gm := *r.GitMeta
		cp.GitMeta = &gm
	}
	if r.Overrides != nil {
		cp.Overrides = make(map[string]TaskOverrideRecord, len(r.Overrides))
		for k, v := range r.Overrides {
			cp.Overrides[k] = TaskOverrideRecord{
				SkipStepIDs: append([]string(nil), v.SkipStepIDs...),
			}
		}
	}
	cp.Nodes = make([]NodeRecord, len(r.Nodes))
	for i := range r.Nodes {
		cp.Nodes[i] = r.Nodes[i]
		cp.Nodes[i].Steps = append([]StepRecord(nil), r.Nodes[i].Steps...)
		for j := range cp.Nodes[i].Steps {
			if len(cp.Nodes[i].Steps[j].Backups) > 0 {
				cp.Nodes[i].Steps[j].Backups = append([]BackupRecord(nil), cp.Nodes[i].Steps[j].Backups...)
			}
		}
	}
	return &cp
}

// NodeStartedPayload 节点开始事件载荷
type NodeStartedPayload struct {
	NodeKey string `json:"nodeKey"`
}

// StepStartedPayload 步骤开始事件载荷
type StepStartedPayload struct {
	NodeKey string `json:"nodeKey"`
	StepID  string `json:"stepId"`
	Type    string `json:"type"`
	Name    string `json:"name"`
}

// StepProgressPayload 上传步骤字节流实时进度载荷
type StepProgressPayload struct {
	NodeKey     string  `json:"nodeKey"`
	StepID      string  `json:"stepId"`
	Transferred int64   `json:"transferred"`
	Total       int64   `json:"total"`
	Percent     float64 `json:"percent"`
	SpeedBps    float64 `json:"speedBps"`
	CurrentFile string  `json:"currentFile,omitempty"`
}

// StepLogPayload 隔离到具体节点与步骤的单行输出载荷
type StepLogPayload struct {
	NodeKey string `json:"nodeKey"`
	StepID  string `json:"stepId"`
	Time    string `json:"time"`
	Level   string `json:"level"` // info | ok | warn | error
	Text    string `json:"text"`
}

// StepFinishedPayload 步骤结束事件载荷
type StepFinishedPayload struct {
	NodeKey    string         `json:"nodeKey"`
	StepID     string         `json:"stepId"`
	Status     string         `json:"status"`
	DurationMs int64          `json:"durationMs"`
	Error      string         `json:"error,omitempty"`
	Backups    []BackupRecord `json:"backups,omitempty"`
}

// CanaryWaitingPayload 金丝雀暂停等待人工放行事件载荷
type CanaryWaitingPayload struct {
	TaskID         string `json:"taskId"`
	TaskName       string `json:"taskName"`
	ServerName     string `json:"serverName"`
	RemainingCount int    `json:"remainingCount"`
	Message        string `json:"message"`
}

// NodeFinishedPayload 节点结束事件载荷
type NodeFinishedPayload struct {
	NodeKey      string `json:"nodeKey"`
	Status       string `json:"status"`
	DurationMs   int64  `json:"durationMs"`
	FailedStepID string `json:"failedStepId,omitempty"`
	Error        string `json:"error,omitempty"`
}
