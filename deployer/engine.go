package deployer

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"multi-service-deploy/config"
	"multi-service-deploy/logger"
)

// 命令与传输步骤默认超时时间（秒）
const (
	DefaultLocalCmdTimeoutSec  = 600
	DefaultRemoteCmdTimeoutSec = 300
	DefaultUploadTimeoutSec    = 1800
	DefaultStallTimeoutSec     = 90
)

// PlanTask 单个任务在本次运行中的执行计划
type PlanTask struct {
	Task            config.TaskConfig
	Servers         []config.ServerConfig
	SkipStepIDs     map[string]bool
	SkipLocalOnce   bool
	Strategy        string
	RollbackBackups map[string][]BackupRecord // serverID -> 待恢复的备份记录列表
}

// RunPlan 完整多波次发布计划
type RunPlan struct {
	RunID              string
	EnvID              string
	EnvName            string
	EnvLevel           string
	EnvVars            map[string]string
	SecretValues       []string
	WorkspaceRoot      string
	Note               string
	Trigger            string
	Strategy           string
	RollbackOf         string
	Stages             [][]PlanTask
	MaxWorkers         int
	MaxPerServer       int
	Overrides          map[string]TaskOverrideRecord
	OnEvent            func(RunEvent)
	WaitCanaryContinue func(context.Context, CanaryWaitingPayload) error
	SSHPool            *SSHPool
}

type runExecContext struct {
	envID         string
	envName       string
	envLevel      string
	envVars       map[string]string
	redactor      *config.SecretRedactor
	sshPool       *SSHPool
	workspaceRoot string
	runID         string
}

type nodePlan struct {
	record   NodeRecord
	task     config.TaskConfig
	server   config.ServerConfig
	steps    []config.StepConfig
	stageIdx int
	isLocal  bool
	strategy string
}

// NewRunID 生成带毫秒精度的唯一批次编号（避免 1 秒内连发或快速重试碰撞）
func NewRunID() string {
	return strings.ReplaceAll(time.Now().Format("20060102-150405.000"), ".", "-")
}

func cloneTaskOverrides(src map[string]TaskOverrideRecord) map[string]TaskOverrideRecord {
	if len(src) == 0 {
		return nil
	}
	cp := make(map[string]TaskOverrideRecord, len(src))
	for k, v := range src {
		cp[k] = TaskOverrideRecord{
			SkipStepIDs: append([]string(nil), v.SkipStepIDs...),
		}
	}
	return cp
}

// ExecutePlan 执行发布计划：波次间串行（前置失败自动熔断后续波次），波内按 Worker Pool 并发限流
func ExecutePlan(ctx context.Context, plan *RunPlan) (*RunRecord, error) {
	if plan == nil {
		return nil, fmt.Errorf("发布计划不能为空")
	}
	maxWorkers := plan.MaxWorkers
	if maxWorkers <= 0 {
		maxWorkers = config.DefaultMaxWorkers
	}
	maxPerServer := plan.MaxPerServer
	if maxPerServer < 0 {
		maxPerServer = config.DefaultMaxPerServer
	}
	runID := strings.TrimSpace(plan.RunID)
	if runID == "" {
		runID = NewRunID()
	}

	overridesCopy := cloneTaskOverrides(plan.Overrides)

	trigger := strings.TrimSpace(plan.Trigger)
	if trigger == "" {
		trigger = "web"
	}
	strategy := strings.ToLower(strings.TrimSpace(plan.Strategy))
	if strategy == "" {
		strategy = config.StrategyParallel
	}
	execCtx := runExecContext{
		envID:         plan.EnvID,
		envName:       plan.EnvName,
		envLevel:      plan.EnvLevel,
		envVars:       plan.EnvVars,
		redactor:      config.NewSecretRedactor(plan.SecretValues),
		sshPool:       plan.SSHPool,
		workspaceRoot: plan.WorkspaceRoot,
		runID:         runID,
	}

	startTime := time.Now()
	var gitDir string
	if strings.TrimSpace(plan.WorkspaceRoot) != "" {
		gitDir = strings.TrimSpace(plan.WorkspaceRoot)
	} else if len(plan.Stages) > 0 && len(plan.Stages[0]) > 0 {
		gitDir = strings.TrimSpace(plan.Stages[0][0].Task.WorkDir)
	}
	rec := &RunRecord{
		ID:         runID,
		EnvID:      plan.EnvID,
		EnvName:    plan.EnvName,
		Status:     StatusRunning,
		Note:       strings.TrimSpace(plan.Note),
		Trigger:    trigger,
		Strategy:   strategy,
		RollbackOf: strings.TrimSpace(plan.RollbackOf),
		GitMeta:    DetectLocalGitMeta(gitDir),
		Start:      startTime,
		Overrides:  overridesCopy,
		Nodes:      make([]NodeRecord, 0),
	}

	// 按阶段预先展开节点计划树，保证前端一进入监控页即可看到完整结构
	stageNodePlans := make([][][]nodePlan, len(plan.Stages))
	nodeIdxByKey := make(map[string]int)
	var serverSems map[string]chan struct{}
	if maxPerServer > 0 {
		serverSems = make(map[string]chan struct{})
	}

	for sIdx, stage := range plan.Stages {
		stageNodePlans[sIdx] = make([][]nodePlan, len(stage))
		for tIdx, pt := range stage {
			nps := buildTaskNodePlans(sIdx, pt, plan.Strategy)
			for i := range nps {
				if serverSems != nil && !nps[i].isLocal && nps[i].server.ID != "" {
					if _, ok := serverSems[nps[i].server.ID]; !ok {
						serverSems[nps[i].server.ID] = make(chan struct{}, maxPerServer)
					}
				}
				baseKey := nps[i].record.NodeKey
				finalKey := baseKey
				if _, exists := nodeIdxByKey[finalKey]; exists {
					finalKey = fmt.Sprintf("%s@s%d", baseKey, sIdx+1)
					for suffix := 2; ; suffix++ {
						if _, dup := nodeIdxByKey[finalKey]; !dup {
							break
						}
						finalKey = fmt.Sprintf("%s@s%d#%d", baseKey, sIdx+1, suffix)
					}
				}
				nps[i].record.NodeKey = finalKey
				nodeIdxByKey[finalKey] = len(rec.Nodes)
				rec.Nodes = append(rec.Nodes, nps[i].record)
			}
			stageNodePlans[sIdx][tIdx] = nps
		}
	}
	rec.TotalNodes = len(rec.Nodes)

	var recMu sync.Mutex
	canaryGate := make(chan struct{}, 1)
	emit := func(typ string, payload any) {
		if plan.OnEvent != nil {
			plan.OnEvent(RunEvent{Type: typ, Payload: payload})
		}
	}

	updateNode := func(key string, fn func(*NodeRecord)) {
		recMu.Lock()
		if idx, ok := nodeIdxByKey[key]; ok {
			fn(&rec.Nodes[idx])
		}
		recMu.Unlock()
	}

	snapshotRun := func() *RunRecord {
		recMu.Lock()
		defer recMu.Unlock()
		return rec.Clone()
	}

	emit(EventRunStarted, snapshotRun())
	logger.System("开始发布批次 #%s（环境: %s，共 %d 个执行节点，最大并发 %d）", runID, plan.EnvName, rec.TotalNodes, maxWorkers)

	sem := make(chan struct{}, maxWorkers)
	aborted := false

	for _, taskGroups := range stageNodePlans {
		if aborted || ctx.Err() != nil {
			reason := "前置阶段失败，已跳过"
			if ctx.Err() != nil {
				reason = "发布已中止"
			}
			for _, nps := range taskGroups {
				for _, np := range nps {
					markNodeSkipped(np.record.NodeKey, reason, updateNode, emit)
				}
			}
			continue
		}

		var stageFailed atomic.Int32
		var wg sync.WaitGroup

		for _, nps := range taskGroups {
			if len(nps) == 0 {
				continue
			}
			wg.Add(1)
			go func(group []nodePlan) {
				defer wg.Done()

				var localPlan *nodePlan
				srvPlans := make([]nodePlan, 0, len(group))
				for i := range group {
					if group[i].isLocal {
						localPlan = &group[i]
					} else {
						srvPlans = append(srvPlans, group[i])
					}
				}

				// 1. 若任务有本机一次性前置步骤，先经信号量限流后在本机执行（执行完即释放令牌，防止与服务器发布死锁）
				if localPlan != nil {
					select {
					case sem <- struct{}{}:
					case <-ctx.Done():
						markNodeSkipped(localPlan.record.NodeKey, "发布已中止", updateNode, emit)
						for _, sp := range srvPlans {
							markNodeSkipped(sp.record.NodeKey, "发布已中止", updateNode, emit)
						}
						return
					}
					ok := func() bool {
						defer func() { <-sem }()
						return runSingleNode(ctx, *localPlan, execCtx, updateNode, emit)
					}()
					if !ok {
						stageFailed.Add(1)
						for _, sp := range srvPlans {
							markNodeSkipped(sp.record.NodeKey, "本机步骤失败，已跳过目标机发布", updateNode, emit)
						}
						return
					}
				}

				if len(srvPlans) == 0 {
					return
				}

				runOneServer := func(np nodePlan) bool {
					var srvSem chan struct{}
					if serverSems != nil && np.server.ID != "" {
						srvSem = serverSems[np.server.ID]
					}
					if srvSem != nil {
						select {
						case srvSem <- struct{}{}:
							defer func() { <-srvSem }()
						case <-ctx.Done():
							markNodeSkipped(np.record.NodeKey, "发布已中止", updateNode, emit)
							return false
						}
					}
					select {
					case sem <- struct{}{}:
						defer func() { <-sem }()
					case <-ctx.Done():
						markNodeSkipped(np.record.NodeKey, "发布已中止", updateNode, emit)
						return false
					}
					return runSingleNode(ctx, np, execCtx, updateNode, emit)
				}

				taskStrategy := srvPlans[0].strategy
				switch taskStrategy {
				case config.StrategyRolling:
					for i, sp := range srvPlans {
						if ctx.Err() != nil {
							for j := i; j < len(srvPlans); j++ {
								markNodeSkipped(srvPlans[j].record.NodeKey, "发布已中止", updateNode, emit)
							}
							return
						}
						if !runOneServer(sp) {
							stageFailed.Add(1)
							for j := i + 1; j < len(srvPlans); j++ {
								markNodeSkipped(srvPlans[j].record.NodeKey, "滚动发布前序节点失败，已熔断", updateNode, emit)
							}
							return
						}
					}

				case config.StrategyCanary:
					first := srvPlans[0]
					if !runOneServer(first) {
						stageFailed.Add(1)
						for j := 1; j < len(srvPlans); j++ {
							markNodeSkipped(srvPlans[j].record.NodeKey, "金丝雀首台节点失败，已熔断", updateNode, emit)
						}
						return
					}
					if len(srvPlans) > 1 && plan.WaitCanaryContinue != nil {
						select {
						case canaryGate <- struct{}{}:
						case <-ctx.Done():
							for j := 1; j < len(srvPlans); j++ {
								markNodeSkipped(srvPlans[j].record.NodeKey, "发布已中止", updateNode, emit)
							}
							return
						}
						payload := CanaryWaitingPayload{
							TaskID:         first.task.ID,
							TaskName:       first.task.Name,
							ServerName:     first.server.Name,
							RemainingCount: len(srvPlans) - 1,
							Message:        fmt.Sprintf("金丝雀节点 %s (%s) 已完成，等待确认后继续发布其余 %d 台服务器", first.task.Name, first.server.Name, len(srvPlans)-1),
						}
						recMu.Lock()
						rec.CanaryPaused = true
						rec.CanaryMessage = payload.Message
						recMu.Unlock()
						emit(EventCanaryWaiting, payload)
						wErr := plan.WaitCanaryContinue(ctx, payload)
						recMu.Lock()
						rec.CanaryPaused = false
						rec.CanaryMessage = ""
						recMu.Unlock()
						emit(EventCanaryResumed, payload)
						<-canaryGate
						if wErr != nil {
							reason := "发布已中止"
							if ctx.Err() == nil {
								reason = wErr.Error()
							}
							for j := 1; j < len(srvPlans); j++ {
								markNodeSkipped(srvPlans[j].record.NodeKey, reason, updateNode, emit)
							}
							return
						}
					}
					var srvWG sync.WaitGroup
					for _, sp := range srvPlans[1:] {
						if ctx.Err() != nil {
							markNodeSkipped(sp.record.NodeKey, "发布已中止", updateNode, emit)
							continue
						}
						srvWG.Add(1)
						go func(np nodePlan) {
							defer srvWG.Done()
							if !runOneServer(np) {
								stageFailed.Add(1)
							}
						}(sp)
					}
					srvWG.Wait()

				default:
					// 2. 并发发布该任务绑定的各台服务器（先占单机并发信号量，再占全局 Worker Pool 信号量，防止阻塞单机占满全局池）
					var srvWG sync.WaitGroup
					for _, sp := range srvPlans {
						if ctx.Err() != nil {
							markNodeSkipped(sp.record.NodeKey, "发布已中止", updateNode, emit)
							continue
						}
						srvWG.Add(1)
						go func(np nodePlan) {
							defer srvWG.Done()
							if !runOneServer(np) {
								stageFailed.Add(1)
							}
						}(sp)
					}
					srvWG.Wait()
				}
			}(nps)
		}
		wg.Wait()

		if stageFailed.Load() > 0 || ctx.Err() != nil {
			aborted = true
		}
	}

	// 统计最终结果
	recMu.Lock()
	rec.End = time.Now()
	rec.DurationMs = rec.End.Sub(rec.Start).Milliseconds()
	okCnt, failCnt := 0, 0
	for _, n := range rec.Nodes {
		switch n.Status {
		case StatusOK:
			okCnt++
		case StatusFailed:
			failCnt++
		}
	}
	rec.SuccessNodes = okCnt
	rec.FailedNodes = failCnt
	if ctx.Err() != nil {
		rec.Status = StatusCanceled
	} else if failCnt > 0 {
		rec.Status = StatusFailed
	} else {
		rec.Status = StatusSuccess
	}
	recMu.Unlock()

	finalSnap := snapshotRun()
	emit(EventRunFinished, finalSnap)
	if finalSnap.Status == StatusSuccess {
		logger.Success("发布批次 #%s 完成：全部 %d 个节点成功，总耗时 %dms", runID, okCnt, finalSnap.DurationMs)
	} else {
		logger.Error("发布批次 #%s 结束（状态: %s）：成功 %d / 失败 %d，总耗时 %dms", runID, finalSnap.Status, okCnt, failCnt, finalSnap.DurationMs)
	}
	return finalSnap, nil
}

func effectiveTaskStrategy(planStrategy, taskOverrideStrategy, taskConfigStrategy string) string {
	for _, cand := range []string{taskOverrideStrategy, planStrategy, taskConfigStrategy} {
		s := strings.ToLower(strings.TrimSpace(cand))
		if s == config.StrategyParallel || s == config.StrategyRolling || s == config.StrategyCanary {
			return s
		}
	}
	return config.StrategyParallel
}

func buildTaskNodePlans(stageIdx int, pt PlanTask, planStrategy string) []nodePlan {
	localSteps := make([]config.StepConfig, 0)
	nodeSteps := make([]config.StepConfig, 0)
	strategy := effectiveTaskStrategy(planStrategy, pt.Strategy, pt.Task.DeployStrategy)

	for _, st := range pt.Task.Steps {
		if !st.IsEnabled() || (pt.SkipStepIDs != nil && pt.SkipStepIDs[st.ID]) {
			continue
		}
		if st.Type == config.StepLocalCmd && st.IsRunOnce() {
			if !pt.SkipLocalOnce {
				localSteps = append(localSteps, st)
			}
			continue
		}
		nodeSteps = append(nodeSteps, st)
	}

	out := make([]nodePlan, 0, len(pt.Servers)+1)
	if len(localSteps) > 0 {
		key := pt.Task.ID + ":__local__"
		out = append(out, nodePlan{
			record: NodeRecord{
				NodeKey:     key,
				TaskID:      pt.Task.ID,
				TaskName:    pt.Task.Name,
				ServerName:  "本机控制端",
				StageIndex:  stageIdx,
				IsLocalOnce: true,
				Status:      StatusPending,
				Steps:       toStepRecords(localSteps),
			},
			task:     pt.Task,
			steps:    localSteps,
			stageIdx: stageIdx,
			isLocal:  true,
			strategy: strategy,
		})
	}

	for _, srv := range pt.Servers {
		srvSteps := nodeSteps
		if len(pt.RollbackBackups) > 0 {
			if bks := pt.RollbackBackups[srv.ID]; len(bks) > 0 {
				rbSteps := make([]config.StepConfig, 0, len(bks)+len(nodeSteps))
				for idx := len(bks) - 1; idx >= 0; idx-- {
					bk := bks[idx]
					rbSteps = append(rbSteps, config.StepConfig{
						ID:                 fmt.Sprintf("rb-%d", len(bks)-idx),
						Type:               config.StepRollbackRestore,
						Name:               "恢复备份 " + path.Base(bk.TargetPath),
						RemotePath:         bk.TargetPath,
						RollbackBackupPath: bk.BackupPath,
					})
				}
				rbSteps = append(rbSteps, nodeSteps...)
				srvSteps = rbSteps
			}
		}
		if len(srvSteps) == 0 && len(localSteps) > 0 {
			// 任务只有 runOnce 本地步骤时，无需为服务器再造空节点
			continue
		}
		key := pt.Task.ID + ":" + srv.ID
		out = append(out, nodePlan{
			record: NodeRecord{
				NodeKey:    key,
				TaskID:     pt.Task.ID,
				TaskName:   pt.Task.Name,
				ServerID:   srv.ID,
				ServerName: srv.Name,
				ServerHost: srv.Host,
				StageIndex: stageIdx,
				Status:     StatusPending,
				Steps:      toStepRecords(srvSteps),
			},
			task:     pt.Task,
			server:   srv,
			steps:    srvSteps,
			stageIdx: stageIdx,
			strategy: strategy,
		})
	}
	return out
}

func toStepRecords(steps []config.StepConfig) []StepRecord {
	recs := make([]StepRecord, len(steps))
	for i, st := range steps {
		recs[i] = StepRecord{
			StepID: st.ID,
			Name:   st.Name,
			Type:   st.Type,
			Status: StatusPending,
		}
	}
	return recs
}

func markNodeSkipped(nodeKey, reason string, updateNode func(string, func(*NodeRecord)), emit func(string, any)) {
	updateNode(nodeKey, func(n *NodeRecord) {
		n.Status = StatusSkipped
		n.Error = reason
		for i := range n.Steps {
			if n.Steps[i].Status == StatusPending {
				n.Steps[i].Status = StatusSkipped
			}
		}
	})
	emit(EventNodeFinished, NodeFinishedPayload{
		NodeKey: nodeKey,
		Status:  StatusSkipped,
		Error:   reason,
	})
}

// RenderStepWithVars 按运行上下文变量渲染单个步骤的命令、路径与探活地址（返回渲染后的副本）
func RenderStepWithVars(st config.StepConfig, vars map[string]string, workspaceRoot, taskWorkDir string) config.StepConfig {
	out := st
	out.Command = config.RenderTemplate(st.Command, vars)
	out.OnFailCommand = config.RenderTemplate(st.OnFailCommand, vars)
	out.LocalPath = config.RenderTemplate(st.LocalPath, vars)
	out.RemotePath = config.RenderTemplate(st.RemotePath, vars)
	out.CheckURL = config.RenderTemplate(st.CheckURL, vars)
	renderedStepDir := config.RenderTemplate(st.WorkDir, vars)
	if st.Type == config.StepLocalCmd {
		out.WorkDir = config.ResolveWorkDir(workspaceRoot, taskWorkDir, renderedStepDir)
	} else {
		out.WorkDir = renderedStepDir
	}
	return out
}

func runSingleNode(ctx context.Context, np nodePlan, execCtx runExecContext, updateNode func(string, func(*NodeRecord)), emit func(string, any)) bool {
	nodeStart := time.Now()
	nodeKey := np.record.NodeKey
	label := np.task.Name
	if !np.isLocal && np.server.Name != "" {
		label = fmt.Sprintf("%s@%s", np.task.Name, np.server.Name)
	}
	log := logger.NewServiceLogger(label, np.stageIdx)

	var srvRef *config.ServerConfig
	if !np.isLocal && (np.server.ID != "" || np.server.Host != "") {
		srvRef = &np.server
	}
	stepVars := config.BuildStepVars(execCtx.envID, execCtx.envName, execCtx.envLevel, execCtx.envVars, np.task, srvRef, execCtx.runID)
	taskWorkDir := config.RenderTemplate(np.task.WorkDir, stepVars)
	baseWorkDir := config.ResolveWorkDir(execCtx.workspaceRoot, taskWorkDir, "")

	updateNode(nodeKey, func(n *NodeRecord) { n.Status = StatusRunning })
	emit(EventNodeStarted, NodeStartedPayload{NodeKey: nodeKey})

	var sshClient *SSHClient
	var pooledConn *PooledSSHConn
	var uploader *SFTPUploader
	defer func() {
		if uploader != nil {
			_ = uploader.Close()
		}
		if pooledConn != nil {
			pooledConn.Release()
		} else if sshClient != nil {
			_ = sshClient.Close()
		}
	}()

	ensureSSH := func() (*SSHClient, error) {
		if sshClient != nil && sshClient.IsAlive() {
			return sshClient, nil
		}
		if pooledConn != nil {
			pooledConn.Invalidate()
			pooledConn = nil
			sshClient = nil
		}
		if execCtx.sshPool != nil {
			pc, err := execCtx.sshPool.Acquire(ctx, np.server, log)
			if err != nil {
				return nil, err
			}
			pooledConn = pc
			sshClient = pc.Client
			return sshClient, nil
		}
		c, err := NewSSHClientContext(ctx, np.server, log)
		if err != nil {
			return nil, err
		}
		sshClient = c
		return sshClient, nil
	}

	ensureSFTP := func() (*SFTPUploader, error) {
		if uploader != nil {
			return uploader, nil
		}
		c, err := ensureSSH()
		if err != nil {
			return nil, err
		}
		u, err := NewSFTPUploader(c, log)
		if err != nil {
			return nil, err
		}
		uploader = u
		return uploader, nil
	}

	var failedStepID string
	var nodeErr error

	for idx, rawStep := range np.steps {
		if err := ctx.Err(); err != nil {
			updateNode(nodeKey, func(n *NodeRecord) {
				for k := idx; k < len(n.Steps); k++ {
					if n.Steps[k].Status == StatusPending {
						n.Steps[k].Status = StatusSkipped
					}
				}
			})
			nodeErr = err
			failedStepID = rawStep.ID
			break
		}

		stepStart := time.Now()
		updateNode(nodeKey, func(n *NodeRecord) {
			if idx < len(n.Steps) {
				n.Steps[idx].Status = StatusRunning
			}
		})
		emit(EventStepStarted, StepStartedPayload{
			NodeKey: nodeKey,
			StepID:  rawStep.ID,
			Type:    rawStep.Type,
			Name:    rawStep.Name,
		})

		stepLog := func(level, text string) {
			if execCtx.redactor != nil {
				text = execCtx.redactor.Redact(text)
			}
			emit(EventStepLog, StepLogPayload{
				NodeKey: nodeKey,
				StepID:  rawStep.ID,
				Time:    time.Now().Format("15:04:05"),
				Level:   level,
				Text:    text,
			})
		}

		var err error
		var stepBackups []BackupRecord
		step := RenderStepWithVars(rawStep, stepVars, execCtx.workspaceRoot, taskWorkDir)

		switch step.Type {
		case config.StepLocalCmd:
			timeoutSec := step.TimeoutSec
			if timeoutSec <= 0 {
				timeoutSec = DefaultLocalCmdTimeoutSec
			}
			stepCtx, stepCancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
			err = ExecuteLocalCommandDirContext(stepCtx, step.Command, step.WorkDir, nil, log, func(line string) {
				stepLog("info", line)
			})
			stepCancel()

		case config.StepUpload:
			var up *SFTPUploader
			up, err = ensureSFTP()
			if err == nil {
				uploadTimeoutSec := step.UploadTimeoutSec
				if uploadTimeoutSec <= 0 {
					uploadTimeoutSec = DefaultUploadTimeoutSec
				}
				stallTimeoutSec := step.StallTimeoutSec
				if stallTimeoutSec <= 0 {
					stallTimeoutSec = DefaultStallTimeoutSec
				}
				stepCtx, stepCancel := context.WithTimeout(ctx, time.Duration(uploadTimeoutSec)*time.Second)
				var upStats *UploadStats
				upStats, err = up.UploadStepContext(stepCtx, UploadStepOptions{
					LocalPath:       step.LocalPath,
					BaseWorkDir:     baseWorkDir,
					RemotePath:      step.RemotePath,
					Exclude:         step.Exclude,
					CleanRemote:     step.CleanRemote,
					BackupRemote:    step.BackupRemote,
					BackupKeep:      step.BackupKeep,
					TransferMode:    step.TransferMode,
					StallTimeoutSec: stallTimeoutSec,
					VerifyHash:      step.VerifyHash,
					OnProgress: func(p UploadProgress) {
						emit(EventStepProgress, StepProgressPayload{
							NodeKey:     nodeKey,
							StepID:      step.ID,
							Transferred: p.Transferred,
							Total:       p.Total,
							Percent:     p.Percent,
							SpeedBps:    p.SpeedBps,
							CurrentFile: p.CurrentFile,
						})
					},
					OnLog: func(line string) { stepLog("info", line) },
				})
				stepCancel()
				if upStats != nil && len(upStats.Backups) > 0 {
					stepBackups = upStats.Backups
				}
			}

		case config.StepRollbackRestore:
			var up *SFTPUploader
			up, err = ensureSFTP()
			if err == nil {
				rbTimeoutSec := step.UploadTimeoutSec
				if rbTimeoutSec <= 0 {
					rbTimeoutSec = DefaultUploadTimeoutSec
				}
				stepCtx, stepCancel := context.WithTimeout(ctx, time.Duration(rbTimeoutSec)*time.Second)
				var preBak *BackupRecord
				preBak, err = up.RestoreBackupContext(stepCtx, step.RemotePath, step.RollbackBackupPath, func(line string) {
					stepLog("info", line)
				})
				stepCancel()
				if preBak != nil {
					stepBackups = append(stepBackups, *preBak)
				}
			}

		case config.StepRemoteCmd:
			var c *SSHClient
			c, err = ensureSSH()
			if err == nil {
				timeoutSec := step.TimeoutSec
				if timeoutSec <= 0 {
					timeoutSec = DefaultRemoteCmdTimeoutSec
				}
				stepCtx, stepCancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
				err = c.ExecuteRemoteCommandWithOptions(stepCtx, step.Command, step.IsLoadProfile(), func(line string) {
					stepLog("info", line)
				})
				stepCancel()
				if err != nil && strings.TrimSpace(step.OnFailCommand) != "" && ctx.Err() == nil {
					stepLog("warn", "步骤失败，正在执行兜底命令...")
					fbClient := c
					if fbClient == nil || !fbClient.IsAlive() {
						stepLog("warn", "SSH 连接已断开，正在重连后执行兜底命令...")
						if uploader != nil {
							_ = uploader.Close()
							uploader = nil
						}
						if sshClient != nil {
							_ = sshClient.Close()
							sshClient = nil
						}
						fbClient, _ = ensureSSH()
					}
					if fbClient == nil {
						stepLog("error", "兜底命令执行失败: 无法重建 SSH 连接")
					} else {
						fbCtx, fbCancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
						fbErr := fbClient.ExecuteRemoteCommandWithOptions(fbCtx, step.OnFailCommand, step.IsLoadProfile(), func(line string) {
							stepLog("warn", line)
						})
						fbCancel()
						if fbErr != nil {
							stepLog("error", "兜底命令执行失败: "+fbErr.Error())
						} else {
							stepLog("ok", "兜底命令执行完成")
						}
					}
				}
			}

		case config.StepHealthCheck:
			var c *SSHClient
			if !np.isLocal && np.server.Host != "" {
				c, err = ensureSSH()
			}
			if err == nil {
				err = RunHealthCheck(ctx, c, np.server, step, func(line string) {
					stepLog("info", line)
				})
			}

		default:
			err = fmt.Errorf("未知的步骤类型 %q", step.Type)
		}

		stepDur := time.Since(stepStart).Milliseconds()
		if err != nil {
			stepLog("error", err.Error())
			log.Error("步骤 [%s] 失败: %v", step.Name, err)
			updateNode(nodeKey, func(n *NodeRecord) {
				if idx < len(n.Steps) {
					n.Steps[idx].Status = StatusFailed
					n.Steps[idx].DurationMs = stepDur
					n.Steps[idx].Error = err.Error()
					n.Steps[idx].Backups = stepBackups
				}
				for k := idx + 1; k < len(n.Steps); k++ {
					n.Steps[k].Status = StatusSkipped
				}
			})
			emit(EventStepFinished, StepFinishedPayload{
				NodeKey:    nodeKey,
				StepID:     step.ID,
				Status:     StatusFailed,
				DurationMs: stepDur,
				Error:      err.Error(),
				Backups:    stepBackups,
			})
			failedStepID = step.ID
			nodeErr = err
			break
		}

		stepLog("ok", fmt.Sprintf("步骤完成（耗时 %dms）", stepDur))
		updateNode(nodeKey, func(n *NodeRecord) {
			if idx < len(n.Steps) {
				n.Steps[idx].Status = StatusOK
				n.Steps[idx].DurationMs = stepDur
				n.Steps[idx].Backups = stepBackups
			}
		})
		emit(EventStepFinished, StepFinishedPayload{
			NodeKey:    nodeKey,
			StepID:     step.ID,
			Status:     StatusOK,
			DurationMs: stepDur,
			Backups:    stepBackups,
		})
	}

	nodeDur := time.Since(nodeStart).Milliseconds()
	if nodeErr != nil {
		finalStatus := StatusFailed
		if ctx.Err() != nil {
			finalStatus = StatusCanceled
		}
		updateNode(nodeKey, func(n *NodeRecord) {
			n.Status = finalStatus
			n.DurationMs = nodeDur
			n.FailedStepID = failedStepID
			n.Error = nodeErr.Error()
		})
		emit(EventNodeFinished, NodeFinishedPayload{
			NodeKey:      nodeKey,
			Status:       finalStatus,
			DurationMs:   nodeDur,
			FailedStepID: failedStepID,
			Error:        nodeErr.Error(),
		})
		return false
	}

	log.Success("节点完成（耗时 %dms）", nodeDur)
	updateNode(nodeKey, func(n *NodeRecord) {
		n.Status = StatusOK
		n.DurationMs = nodeDur
	})
	emit(EventNodeFinished, NodeFinishedPayload{
		NodeKey:    nodeKey,
		Status:     StatusOK,
		DurationMs: nodeDur,
	})
	return true
}

// RetryOptions 控制失败重试计划的生成范围
type RetryOptions struct {
	MaxWorkers           int
	IncludeSkippedStages bool
}

// BuildRetryPlan 根据前一次运行记录构造仅重试失败/中止节点的发布计划（保留原波次顺序与覆盖服务器）
func BuildRetryPlan(cfg *config.EnvConfig, prev *RunRecord, maxWorkers int) (*RunPlan, error) {
	return BuildRetryPlanWithOptions(cfg, prev, RetryOptions{MaxWorkers: maxWorkers})
}

// BuildRetryPlanWithOptions 支持选择是否接续因前置失败而被熔断跳过的后续波次或滚动/金丝雀节点
func BuildRetryPlanWithOptions(cfg *config.EnvConfig, prev *RunRecord, opts RetryOptions) (*RunPlan, error) {
	if cfg == nil || prev == nil {
		return nil, fmt.Errorf("缺少环境配置或历史记录，无法生成重试计划")
	}

	type taskBucket struct {
		taskID      string
		localFailed bool
		allSrvs     []string
		allSeen     map[string]bool
		failedSrvs  []string
		failedSeen  map[string]bool
	}
	type stageBucket struct {
		taskOrder []string
		tasks     map[string]*taskBucket
	}

	stageMap := make(map[int]*stageBucket)
	stageIndices := make([]int, 0)
	hasRetryable := false

	for _, n := range prev.Nodes {
		sb, ok := stageMap[n.StageIndex]
		if !ok {
			sb = &stageBucket{tasks: make(map[string]*taskBucket)}
			stageMap[n.StageIndex] = sb
			stageIndices = append(stageIndices, n.StageIndex)
		}
		tb, ok := sb.tasks[n.TaskID]
		if !ok {
			tb = &taskBucket{
				taskID:     n.TaskID,
				allSeen:    make(map[string]bool),
				failedSeen: make(map[string]bool),
			}
			sb.tasks[n.TaskID] = tb
			sb.taskOrder = append(sb.taskOrder, n.TaskID)
		}
		if !n.IsLocalOnce && n.ServerID != "" && !tb.allSeen[n.ServerID] {
			tb.allSeen[n.ServerID] = true
			tb.allSrvs = append(tb.allSrvs, n.ServerID)
		}
		retryThis := n.Status == StatusFailed || n.Status == StatusCanceled || (opts.IncludeSkippedStages && n.Status == StatusSkipped)
		if !retryThis {
			continue
		}
		hasRetryable = true
		if n.IsLocalOnce {
			tb.localFailed = true
		} else if n.ServerID != "" && !tb.failedSeen[n.ServerID] {
			tb.failedSeen[n.ServerID] = true
			tb.failedSrvs = append(tb.failedSrvs, n.ServerID)
		}
	}

	if !hasRetryable {
		return nil, fmt.Errorf("上次批次没有可重试的节点")
	}

	sort.Ints(stageIndices)
	stages := make([][]PlanTask, 0, len(stageIndices))
	for _, sIdx := range stageIndices {
		sb := stageMap[sIdx]
		pts := make([]PlanTask, 0, len(sb.taskOrder))
		for _, tid := range sb.taskOrder {
			tb := sb.tasks[tid]
			if !tb.localFailed && len(tb.failedSrvs) == 0 {
				continue
			}
			t := cfg.FindTask(tid)
			if t == nil {
				continue
			}

			skipLocal := !tb.localFailed
			srvIDs := tb.failedSrvs
			if tb.localFailed {
				srvIDs = tb.allSrvs
			}
			srvs := make([]config.ServerConfig, 0, len(srvIDs))
			for _, sid := range srvIDs {
				if s := cfg.FindServer(sid); s != nil {
					srvs = append(srvs, *s)
				}
			}
			if len(srvs) == 0 && skipLocal {
				continue
			}
			var skipSet map[string]bool
			if ov, ok := prev.Overrides[tid]; ok && len(ov.SkipStepIDs) > 0 {
				skipSet = make(map[string]bool, len(ov.SkipStepIDs))
				for _, sid := range ov.SkipStepIDs {
					skipSet[sid] = true
				}
			}
			pts = append(pts, PlanTask{
				Task:          *t,
				Servers:       srvs,
				SkipStepIDs:   skipSet,
				SkipLocalOnce: skipLocal,
			})
		}
		if len(pts) > 0 {
			stages = append(stages, pts)
		}
	}

	if len(stages) == 0 {
		return nil, fmt.Errorf("失败或待续跑节点对应的任务或服务器已在当前配置中移除")
	}

	return &RunPlan{
		RunID:        NewRunID(),
		EnvID:        prev.EnvID,
		EnvName:      cfg.Meta.Name,
		EnvLevel:     cfg.Meta.Level,
		EnvVars:      cfg.Variables,
		Trigger:      "retry",
		Strategy:     prev.Strategy,
		Note:         prev.Note,
		Stages:       stages,
		MaxWorkers:   opts.MaxWorkers,
		MaxPerServer: config.DefaultMaxPerServer,
		Overrides:    cloneTaskOverrides(prev.Overrides),
	}, nil
}

// BuildRollbackPlan 根据前一次运行记录中的远端备份生成一键回滚计划（恢复备份 + 重跑上传后的重启/探活步骤）
func BuildRollbackPlan(cfg *config.EnvConfig, prev *RunRecord, maxWorkers int) (*RunPlan, error) {
	if cfg == nil || prev == nil {
		return nil, fmt.Errorf("缺少环境配置或历史记录，无法生成回滚计划")
	}

	type rbTaskBucket struct {
		taskID  string
		srvs    []string
		srvSeen map[string]bool
		backups map[string][]BackupRecord
	}
	type rbStageBucket struct {
		taskOrder []string
		tasks     map[string]*rbTaskBucket
	}

	stageMap := make(map[int]*rbStageBucket)
	var stageIndices []int
	totalBackups := 0

	for _, n := range prev.Nodes {
		if n.IsLocalOnce || n.ServerID == "" {
			continue
		}
		var nodeBackups []BackupRecord
		for _, st := range n.Steps {
			if len(st.Backups) > 0 {
				nodeBackups = append(nodeBackups, st.Backups...)
			}
		}
		if len(nodeBackups) == 0 {
			continue
		}
		totalBackups += len(nodeBackups)

		sb, ok := stageMap[n.StageIndex]
		if !ok {
			sb = &rbStageBucket{tasks: make(map[string]*rbTaskBucket)}
			stageMap[n.StageIndex] = sb
			stageIndices = append(stageIndices, n.StageIndex)
		}
		tb, ok := sb.tasks[n.TaskID]
		if !ok {
			tb = &rbTaskBucket{
				taskID:  n.TaskID,
				srvSeen: make(map[string]bool),
				backups: make(map[string][]BackupRecord),
			}
			sb.tasks[n.TaskID] = tb
			sb.taskOrder = append(sb.taskOrder, n.TaskID)
		}
		if !tb.srvSeen[n.ServerID] {
			tb.srvSeen[n.ServerID] = true
			tb.srvs = append(tb.srvs, n.ServerID)
		}
		tb.backups[n.ServerID] = append(tb.backups[n.ServerID], nodeBackups...)
	}

	if totalBackups == 0 {
		return nil, fmt.Errorf("批次 #%s 未产生远端备份记录，无法自动回滚", prev.ID)
	}

	sort.Ints(stageIndices)
	stages := make([][]PlanTask, 0, len(stageIndices))
	for _, sIdx := range stageIndices {
		sb := stageMap[sIdx]
		pts := make([]PlanTask, 0, len(sb.taskOrder))
		for _, tid := range sb.taskOrder {
			tb := sb.tasks[tid]
			t := cfg.FindTask(tid)
			if t == nil {
				continue
			}
			srvs := make([]config.ServerConfig, 0, len(tb.srvs))
			for _, sid := range tb.srvs {
				if s := cfg.FindServer(sid); s != nil {
					srvs = append(srvs, *s)
				}
			}
			if len(srvs) == 0 {
				continue
			}

			// 优先选取显式声明 RollbackHook=true 的启用步骤；若未声明，则回退沿用“最后一个 upload 之后”的兼容策略
			var postSteps []config.StepConfig
			hasExplicitHook := false
			for _, st := range t.Steps {
				if st.IsEnabled() && st.RollbackHook && (st.Type == config.StepRemoteCmd || st.Type == config.StepHealthCheck) {
					hasExplicitHook = true
					postSteps = append(postSteps, st)
				}
			}
			if !hasExplicitHook {
				lastUploadIdx := -1
				for i, st := range t.Steps {
					if st.IsEnabled() && st.Type == config.StepUpload {
						lastUploadIdx = i
					}
				}
				if lastUploadIdx >= 0 && lastUploadIdx+1 < len(t.Steps) {
					for _, st := range t.Steps[lastUploadIdx+1:] {
						if st.IsEnabled() && (st.Type == config.StepRemoteCmd || st.Type == config.StepHealthCheck) {
							postSteps = append(postSteps, st)
						}
					}
				}
			}
			rbTask := *t
			rbTask.Steps = postSteps

			pts = append(pts, PlanTask{
				Task:            rbTask,
				Servers:         srvs,
				SkipLocalOnce:   true,
				RollbackBackups: tb.backups,
			})
		}
		if len(pts) > 0 {
			stages = append(stages, pts)
		}
	}

	if len(stages) == 0 {
		return nil, fmt.Errorf("可回滚节点对应的任务或服务器已在当前配置中移除")
	}

	return &RunPlan{
		RunID:        NewRunID(),
		EnvID:        prev.EnvID,
		EnvName:      cfg.Meta.Name,
		EnvLevel:     cfg.Meta.Level,
		EnvVars:      cfg.Variables,
		SecretValues: config.CollectSecretValues(cfg),
		Trigger:      "rollback",
		Strategy:     prev.Strategy,
		RollbackOf:   prev.ID,
		Note:         "回滚批次 #" + prev.ID,
		Stages:       stages,
		MaxWorkers:   maxWorkers,
		MaxPerServer: config.DefaultMaxPerServer,
	}, nil
}
