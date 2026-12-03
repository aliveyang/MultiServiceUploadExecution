package deployer

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"multi-service-deploy/config"
	"multi-service-deploy/logger"
)

// 命令步骤默认超时时间（秒）
const (
	DefaultLocalCmdTimeoutSec  = 600
	DefaultRemoteCmdTimeoutSec = 300
)

// PlanTask 单个任务在本次运行中的执行计划
type PlanTask struct {
	Task          config.TaskConfig
	Servers       []config.ServerConfig
	SkipStepIDs   map[string]bool
	SkipLocalOnce bool
}

// RunPlan 完整多波次发布计划
type RunPlan struct {
	RunID        string
	EnvID        string
	EnvName      string
	Stages       [][]PlanTask
	MaxWorkers   int
	MaxPerServer int
	Overrides    map[string]TaskOverrideRecord
	OnEvent      func(RunEvent)
}

type nodePlan struct {
	record   NodeRecord
	task     config.TaskConfig
	server   config.ServerConfig
	steps    []config.StepConfig
	stageIdx int
	isLocal  bool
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

	startTime := time.Now()
	rec := &RunRecord{
		ID:        runID,
		EnvID:     plan.EnvID,
		EnvName:   plan.EnvName,
		Status:    StatusRunning,
		Start:     startTime,
		Overrides: overridesCopy,
		Nodes:     make([]NodeRecord, 0),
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
			nps := buildTaskNodePlans(sIdx, pt)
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
						return runSingleNode(ctx, *localPlan, updateNode, emit)
					}()
					if !ok {
						stageFailed.Add(1)
						for _, sp := range srvPlans {
							markNodeSkipped(sp.record.NodeKey, "本机步骤失败，已跳过目标机发布", updateNode, emit)
						}
						return
					}
				}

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
								return
							}
						}
						select {
						case sem <- struct{}{}:
							defer func() { <-sem }()
						case <-ctx.Done():
							markNodeSkipped(np.record.NodeKey, "发布已中止", updateNode, emit)
							return
						}
						if !runSingleNode(ctx, np, updateNode, emit) {
							stageFailed.Add(1)
						}
					}(sp)
				}
				srvWG.Wait()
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

func buildTaskNodePlans(stageIdx int, pt PlanTask) []nodePlan {
	localSteps := make([]config.StepConfig, 0)
	nodeSteps := make([]config.StepConfig, 0)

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
		})
	}

	for _, srv := range pt.Servers {
		if len(nodeSteps) == 0 && len(localSteps) > 0 {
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
				Steps:      toStepRecords(nodeSteps),
			},
			task:     pt.Task,
			server:   srv,
			steps:    nodeSteps,
			stageIdx: stageIdx,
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

func runSingleNode(ctx context.Context, np nodePlan, updateNode func(string, func(*NodeRecord)), emit func(string, any)) bool {
	nodeStart := time.Now()
	nodeKey := np.record.NodeKey
	label := np.task.Name
	if !np.isLocal && np.server.Name != "" {
		label = fmt.Sprintf("%s@%s", np.task.Name, np.server.Name)
	}
	log := logger.NewServiceLogger(label, np.stageIdx)

	updateNode(nodeKey, func(n *NodeRecord) { n.Status = StatusRunning })
	emit(EventNodeStarted, NodeStartedPayload{NodeKey: nodeKey})

	var sshClient *SSHClient
	var uploader *SFTPUploader
	defer func() {
		if uploader != nil {
			_ = uploader.Close()
		}
		if sshClient != nil {
			_ = sshClient.Close()
		}
	}()

	ensureSSH := func() (*SSHClient, error) {
		if sshClient != nil {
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

	for idx, step := range np.steps {
		if err := ctx.Err(); err != nil {
			updateNode(nodeKey, func(n *NodeRecord) {
				for k := idx; k < len(n.Steps); k++ {
					if n.Steps[k].Status == StatusPending {
						n.Steps[k].Status = StatusSkipped
					}
				}
			})
			nodeErr = err
			failedStepID = step.ID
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
			StepID:  step.ID,
			Type:    step.Type,
			Name:    step.Name,
		})

		stepLog := func(level, text string) {
			emit(EventStepLog, StepLogPayload{
				NodeKey: nodeKey,
				StepID:  step.ID,
				Time:    time.Now().Format("15:04:05"),
				Level:   level,
				Text:    text,
			})
		}

		var err error
		switch step.Type {
		case config.StepLocalCmd:
			workDir := strings.TrimSpace(step.WorkDir)
			if workDir == "" {
				workDir = strings.TrimSpace(np.task.WorkDir)
			}
			timeoutSec := step.TimeoutSec
			if timeoutSec <= 0 {
				timeoutSec = DefaultLocalCmdTimeoutSec
			}
			stepCtx, stepCancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
			err = ExecuteLocalCommandDirContext(stepCtx, step.Command, workDir, nil, log, func(line string) {
				stepLog("info", line)
			})
			stepCancel()

		case config.StepUpload:
			var up *SFTPUploader
			up, err = ensureSFTP()
			if err == nil {
				_, err = up.UploadStepContext(ctx, UploadStepOptions{
					LocalPath:    step.LocalPath,
					BaseWorkDir:  np.task.WorkDir,
					RemotePath:   step.RemotePath,
					Exclude:      step.Exclude,
					CleanRemote:  step.CleanRemote,
					BackupRemote: step.BackupRemote,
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
			}
		})
		emit(EventStepFinished, StepFinishedPayload{
			NodeKey:    nodeKey,
			StepID:     step.ID,
			Status:     StatusOK,
			DurationMs: stepDur,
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

// BuildRetryPlan 根据前一次运行记录构造仅重试失败/中止节点的发布计划（保留原波次顺序与覆盖服务器）
func BuildRetryPlan(cfg *config.EnvConfig, prev *RunRecord, maxWorkers int) (*RunPlan, error) {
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
		if n.Status != StatusFailed && n.Status != StatusCanceled {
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
		return nil, fmt.Errorf("上次批次没有失败或中止的节点，无需重试")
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
		return nil, fmt.Errorf("失败节点对应的任务或服务器已在当前配置中移除")
	}

	return &RunPlan{
		RunID:        NewRunID(),
		EnvID:        prev.EnvID,
		EnvName:      cfg.Meta.Name,
		Stages:       stages,
		MaxWorkers:   maxWorkers,
		MaxPerServer: config.DefaultMaxPerServer,
		Overrides:    cloneTaskOverrides(prev.Overrides),
	}, nil
}
