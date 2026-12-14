package deployer

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"multi-service-deploy/config"
	"multi-service-deploy/logger"

	"github.com/pkg/sftp"
)

// UploadProgress 上传实时进度信息
type UploadProgress struct {
	Transferred int64
	Total       int64
	Percent     float64
	SpeedBps    float64
	CurrentFile string
}

// UploadStats 上传完成统计
type UploadStats struct {
	TotalFiles   int
	SkippedFiles int
	TotalBytes   int64
	Duration     time.Duration
	Backups      []BackupRecord
}

// UploadStepOptions 单步 SFTP 上传参数
type UploadStepOptions struct {
	LocalPath       string
	BaseWorkDir     string
	RemotePath      string
	Exclude         []string
	CleanRemote     bool
	BackupRemote    bool
	BackupKeep      int
	TransferMode    string // sftp | archive | incremental
	StallTimeoutSec int    // 零进展停滞超时（秒，<=0 不启用）
	VerifyHash      bool   // 增量模式是否启用远端 sha256 批量校验防时钟偏差
	OnProgress      func(UploadProgress)
	OnLog           func(string)
}

// SFTPUploader 封装 SFTP 文件与目录传输
type SFTPUploader struct {
	sshClient   *SSHClient
	sftpClient  *sftp.Client
	log         *logger.ServiceLogger
	createdDirs map[string]bool
}

// NewSFTPUploader 创建 SFTP 上传器（开启并发写管线提升大文件传输吞吐）
func NewSFTPUploader(sshClient *SSHClient, log *logger.ServiceLogger) (*SFTPUploader, error) {
	if log == nil {
		log = logger.NewServiceLogger("SFTP", 0)
	}
	client, err := sftp.NewClient(
		sshClient.client,
		sftp.UseConcurrentWrites(true),
		sftp.MaxConcurrentRequestsPerFile(64),
		sftp.MaxPacket(32768),
	)
	if err != nil {
		return nil, fmt.Errorf("初始化 SFTP 子系统失败: %w", err)
	}
	return &SFTPUploader{
		sshClient:   sshClient,
		sftpClient:  client,
		log:         log,
		createdDirs: make(map[string]bool),
	}, nil
}

func (u *SFTPUploader) ensureRemoteDir(remoteDir string) error {
	clean := path.Clean(strings.ReplaceAll(strings.TrimSpace(remoteDir), "\\", "/"))
	if clean == "." || clean == "" {
		return nil
	}
	if u.createdDirs != nil && u.createdDirs[clean] {
		return nil
	}
	if err := u.sftpClient.MkdirAll(clean); err != nil {
		return err
	}
	if u.createdDirs != nil {
		u.createdDirs[clean] = true
	}
	return nil
}

func (u *SFTPUploader) invalidateDirCache(target string) {
	if len(u.createdDirs) == 0 {
		return
	}
	clean := path.Clean(strings.ReplaceAll(strings.TrimSpace(target), "\\", "/"))
	for k := range u.createdDirs {
		if k == clean || strings.HasPrefix(k, clean+"/") {
			delete(u.createdDirs, k)
		}
	}
}

// Close 关闭 SFTP 客户端
func (u *SFTPUploader) Close() error {
	if u.sftpClient != nil {
		return u.sftpClient.Close()
	}
	return nil
}

// UploadStepContext 执行上传积木步骤（支持通配符、远端自动备份、高危路径拦截与实时进度回调）
func (u *SFTPUploader) UploadStepContext(ctx context.Context, opts UploadStepOptions) (*UploadStats, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("上传被中止 (canceled): %w", err)
	}

	remotePath := strings.ReplaceAll(strings.TrimSpace(opts.RemotePath), "\\", "/")
	if remotePath == "" {
		return nil, fmt.Errorf("远端路径不能为空")
	}

	sources, err := resolveLocalSources(opts.LocalPath, opts.BaseWorkDir)
	if err != nil {
		return nil, err
	}

	totalBytes, err := calcSourcesTotalBytes(sources, opts.Exclude)
	if err != nil {
		return nil, err
	}

	emit := func(msg string) {
		u.log.Info("%s", msg)
		if opts.OnLog != nil {
			opts.OnLog(msg)
		}
	}

	// 若只有一个目录源，执行目录模式（支持 CleanRemote / BackupRemote）
	if len(sources) == 1 {
		if fi, statErr := os.Stat(sources[0]); statErr == nil && fi.IsDir() {
			return u.uploadSingleDirStep(ctx, sources[0], remotePath, totalBytes, opts, emit)
		}
	}

	// 单文件或多文件（含通配符匹配）模式
	startTime := time.Now()
	tracker := &progressTracker{
		total:     totalBytes,
		startTime: startTime,
		onUpdate:  opts.OnProgress,
	}
	stats := &UploadStats{}

	isTargetDir := strings.HasSuffix(remotePath, "/") || len(sources) > 1
	if isTargetDir && opts.CleanRemote {
		if config.IsDangerousRemotePath(remotePath) {
			return nil, fmt.Errorf("拒绝清理高危远端路径 %q", remotePath)
		}
		cleanedByBackup := false
		if opts.BackupRemote {
			if backed, bakPath, bErr := u.backupIfExists(remotePath, opts.BackupKeep, emit); bErr != nil {
				return nil, bErr
			} else if backed {
				cleanedByBackup = true
				stats.Backups = append(stats.Backups, BackupRecord{
					TargetPath: strings.TrimRight(remotePath, "/"),
					BackupPath: bakPath,
					IsDir:      true,
				})
			}
		}
		if !cleanedByBackup {
			if err := u.cleanRemoteIfExists(remotePath, emit); err != nil {
				return nil, err
			}
		}
	}

	incremental := strings.EqualFold(strings.TrimSpace(opts.TransferMode), config.TransferIncremental) && !opts.CleanRemote
	transferCtx, stopWatchdog, stalled := withStallWatchdog(ctx, opts.StallTimeoutSec, tracker)
	defer stopWatchdog()

	for _, src := range sources {
		if err := transferCtx.Err(); err != nil {
			if stalled.Load() {
				return nil, fmt.Errorf("上传停滞超过 %ds，已自动中止: %w", opts.StallTimeoutSec, err)
			}
			return nil, fmt.Errorf("上传被中止 (canceled): %w", err)
		}
		fi, err := os.Stat(src)
		if err != nil {
			return nil, fmt.Errorf("本地路径 %q 不可访问: %w", src, err)
		}
		if fi.IsDir() {
			targetDir := path.Join(remotePath, filepath.Base(src))
			if err := u.uploadDirContext(transferCtx, src, targetDir, opts.Exclude, incremental, nil, "", targetDir, stats, tracker, emit); err != nil {
				if stalled.Load() {
					return nil, fmt.Errorf("上传停滞超过 %ds，已自动中止: %w", opts.StallTimeoutSec, err)
				}
				return nil, err
			}
			continue
		}

		targetFile := remotePath
		if isTargetDir {
			targetFile = path.Join(remotePath, filepath.Base(src))
		}
		if opts.BackupRemote && !(isTargetDir && opts.CleanRemote) {
			if backed, bakPath, err := u.backupRemoteTarget(targetFile, opts.BackupKeep, emit); err != nil {
				return nil, err
			} else if backed {
				stats.Backups = append(stats.Backups, BackupRecord{
					TargetPath: strings.TrimRight(targetFile, "/"),
					BackupPath: bakPath,
				})
			}
		} else if !isTargetDir && opts.CleanRemote && !opts.BackupRemote {
			if config.IsDangerousRemotePath(targetFile) {
				return nil, fmt.Errorf("拒绝清理高危远端路径 %q", targetFile)
			}
			if err := u.cleanRemoteIfExists(targetFile, emit); err != nil {
				return nil, err
			}
		}
		emit(fmt.Sprintf("正在上传文件: %s -> %s (%s)", src, targetFile, formatBytes(fi.Size())))
		if err := u.uploadFileContext(transferCtx, src, targetFile, incremental, "", "", stats, tracker); err != nil {
			if stalled.Load() {
				return nil, fmt.Errorf("上传停滞超过 %ds，已自动中止: %w", opts.StallTimeoutSec, err)
			}
			return nil, err
		}
	}

	tracker.finish()
	stats.Duration = time.Since(startTime)
	if stats.SkippedFiles > 0 {
		emit(fmt.Sprintf("上传完成：新传 %d 个文件 (%s)，跳过未变更 %d 个，耗时 %v", stats.TotalFiles, formatBytes(stats.TotalBytes), stats.SkippedFiles, stats.Duration.Round(time.Millisecond)))
	} else {
		emit(fmt.Sprintf("上传完成：共 %d 个文件 (%s)，耗时 %v", stats.TotalFiles, formatBytes(stats.TotalBytes), stats.Duration.Round(time.Millisecond)))
	}
	return stats, nil
}

func (u *SFTPUploader) uploadSingleDirStep(ctx context.Context, localDir, remoteDir string, totalBytes int64, opts UploadStepOptions, emit func(string)) (*UploadStats, error) {
	cleaned := false
	var backups []BackupRecord
	overwriteBackupRoot := ""
	trimmedRemoteDir := strings.TrimRight(remoteDir, "/")

	// 非清空模式：严禁 Rename 移走原目录（防止运行时日志/配置丢失及增量失效）
	if opts.BackupRemote {
		if config.IsDangerousRemotePath(remoteDir) {
			return nil, fmt.Errorf("拒绝备份高危远端路径 %q", remoteDir)
		}
		if opts.CleanRemote {
			// 清空模式：沿用整目录 Rename 备份
			if backed, bakPath, err := u.backupIfExists(remoteDir, opts.BackupKeep, emit); err != nil {
				return nil, err
			} else if backed {
				cleaned = true
				backups = append(backups, BackupRecord{
					TargetPath: trimmedRemoteDir,
					BackupPath: bakPath,
					IsDir:      true,
				})
			}
		} else {
			if _, statErr := u.sftpClient.Stat(trimmedRemoteDir); statErr == nil {
				bakPath := fmt.Sprintf("%s.bak.%s", trimmedRemoteDir, strings.ReplaceAll(time.Now().Format("20060102-150405.000"), ".", "-"))
				if u.trySnapshotDir(ctx, trimmedRemoteDir, bakPath, emit) {
					if opts.BackupKeep > 0 {
						u.pruneRemoteBackups(trimmedRemoteDir, opts.BackupKeep, emit)
					}
					backups = append(backups, BackupRecord{
						TargetPath: trimmedRemoteDir,
						BackupPath: bakPath,
						IsDir:      true,
					})
				} else {
					return nil, fmt.Errorf("远端不支持非清空目录快照备份（cp -al / cp -a 均不可用），已中止上传以防回滚丢失运行时文件")
				}
			}
		}
	}

	if opts.CleanRemote && !cleaned {
		if config.IsDangerousRemotePath(remoteDir) {
			return nil, fmt.Errorf("拒绝清理高危远端路径 %q", remoteDir)
		}
		if err := u.cleanRemoteIfExists(remoteDir, emit); err != nil {
			return nil, err
		}
	}

	mode := strings.ToLower(strings.TrimSpace(opts.TransferMode))
	if mode == config.TransferArchive {
		stats, err := u.uploadDirArchiveContext(ctx, localDir, remoteDir, opts.Exclude, opts.StallTimeoutSec, opts.OnProgress, emit)
		if err != nil {
			return nil, err
		}
		stats.Backups = backups
		return stats, nil
	}

	startTime := time.Now()
	tracker := &progressTracker{
		total:     totalBytes,
		startTime: startTime,
		onUpdate:  opts.OnProgress,
	}
	stats := &UploadStats{Backups: backups}
	incremental := mode == config.TransferIncremental && !cleaned && !opts.CleanRemote

	var remoteHashes map[string]string
	if incremental && opts.VerifyHash && u.sshClient != nil {
		if hashes, ok := u.fetchRemoteDirSHA256(ctx, trimmedRemoteDir); ok {
			remoteHashes = hashes
			emit(fmt.Sprintf("已启用远端 SHA256 增量校验（已索引 %d 个远端文件）", len(remoteHashes)))
		}
	}

	transferCtx, stopWatchdog, stalled := withStallWatchdog(ctx, opts.StallTimeoutSec, tracker)
	defer stopWatchdog()

	emit(fmt.Sprintf("正在上传目录: %s -> %s (%s)", localDir, remoteDir, formatBytes(totalBytes)))
	if err := u.uploadDirContext(transferCtx, localDir, trimmedRemoteDir, opts.Exclude, incremental, remoteHashes, overwriteBackupRoot, trimmedRemoteDir, stats, tracker, emit); err != nil {
		if stalled.Load() {
			return nil, fmt.Errorf("上传停滞超过 %ds，已自动中止: %w", opts.StallTimeoutSec, err)
		}
		return nil, err
	}

	if overwriteBackupRoot != "" {
		if _, err := u.sftpClient.Stat(overwriteBackupRoot); err == nil {
			if opts.BackupKeep > 0 {
				u.pruneRemoteBackups(trimmedRemoteDir, opts.BackupKeep, emit)
			}
			stats.Backups = append(stats.Backups, BackupRecord{
				TargetPath: trimmedRemoteDir,
				BackupPath: overwriteBackupRoot,
				IsDir:      true,
			})
		}
	}

	tracker.finish()
	stats.Duration = time.Since(startTime)
	if stats.SkippedFiles > 0 {
		emit(fmt.Sprintf("上传完成：新传 %d 个文件 (%s)，跳过未变更 %d 个，耗时 %v", stats.TotalFiles, formatBytes(stats.TotalBytes), stats.SkippedFiles, stats.Duration.Round(time.Millisecond)))
	} else {
		emit(fmt.Sprintf("上传完成：共 %d 个文件 (%s)，耗时 %v", stats.TotalFiles, formatBytes(stats.TotalBytes), stats.Duration.Round(time.Millisecond)))
	}
	return stats, nil
}

func (u *SFTPUploader) trySnapshotDir(ctx context.Context, remoteDir, bakPath string, emit func(string)) bool {
	if u.sshClient == nil {
		return false
	}
	snapCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	// 优先零拷贝硬链接快照 cp -al；不支持时降级为完整保留拷贝 cp -a，确保回滚整目录完整且保留原运行时文件
	cmdHL := fmt.Sprintf("cp -al %s %s", shellSingleQuote(remoteDir), shellSingleQuote(bakPath))
	if _, err := u.sshClient.ExecuteRemoteCapture(snapCtx, cmdHL); err == nil {
		emit(fmt.Sprintf("已创建零拷贝硬链接目录快照: %s -> %s（保留运行时文件与增量同步）", remoteDir, bakPath))
		return true
	}
	cmdCopy := fmt.Sprintf("cp -a %s %s", shellSingleQuote(remoteDir), shellSingleQuote(bakPath))
	if _, err := u.sshClient.ExecuteRemoteCapture(snapCtx, cmdCopy); err == nil {
		emit(fmt.Sprintf("已创建完整目录副本快照: %s -> %s（保留运行时文件与增量同步）", remoteDir, bakPath))
		return true
	}
	return false
}

func (u *SFTPUploader) fetchRemoteDirSHA256(ctx context.Context, remoteDir string) (map[string]string, bool) {
	if u.sshClient == nil || remoteDir == "" {
		return nil, false
	}
	cmd := fmt.Sprintf("if [ -d %s ]; then cd %s && find . -type f -exec sha256sum {} + 2>/dev/null; fi", shellSingleQuote(remoteDir), shellSingleQuote(remoteDir))
	hashCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	out, err := u.sshClient.ExecuteRemoteCapture(hashCtx, cmd)
	if err != nil {
		return nil, false
	}
	res := make(map[string]string)
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if len(line) < 67 {
			continue
		}
		hashPart := strings.ToLower(line[:64])
		rest := strings.TrimSpace(line[64:])
		rest = strings.TrimPrefix(rest, "*")
		rest = strings.TrimPrefix(rest, "./")
		if rest != "" {
			res[rest] = hashPart
		}
	}
	return res, true
}

func (u *SFTPUploader) backupRemoteTarget(targetFile string, keep int, emit func(string)) (bool, string, error) {
	if config.IsDangerousRemotePath(targetFile) {
		return false, "", fmt.Errorf("拒绝备份高危远端路径 %q", targetFile)
	}
	return u.backupIfExists(targetFile, keep, emit)
}

func (u *SFTPUploader) backupIfExists(remoteTarget string, keep int, emit func(string)) (bool, string, error) {
	if config.IsDangerousRemotePath(remoteTarget) {
		return false, "", fmt.Errorf("拒绝备份高危远端路径 %q", remoteTarget)
	}
	target := strings.TrimRight(remoteTarget, "/")
	if target == "" {
		return false, "", nil
	}
	if _, err := u.sftpClient.Stat(target); err != nil {
		if os.IsNotExist(err) {
			return false, "", nil
		}
		return false, "", fmt.Errorf("检查远端备份目标 %q 失败: %w", target, err)
	}
	bakPath := fmt.Sprintf("%s.bak.%s", target, strings.ReplaceAll(time.Now().Format("20060102-150405.000"), ".", "-"))
	emit(fmt.Sprintf("自动备份旧版本: %s -> %s", target, bakPath))
	if err := u.sftpClient.Rename(target, bakPath); err != nil {
		return false, "", fmt.Errorf("备份远端目标 %q 失败: %w", target, err)
	}
	u.invalidateDirCache(target)
	if keep > 0 {
		u.pruneRemoteBackups(target, keep, emit)
	}
	return true, bakPath, nil
}

func (u *SFTPUploader) pruneRemoteBackups(target string, keep int, emit func(string)) {
	if keep <= 0 || config.IsDangerousRemotePath(target) {
		return
	}
	dir := path.Dir(target)
	prefix := path.Base(target) + ".bak."
	entries, err := u.sftpClient.ReadDir(dir)
	if err != nil {
		return
	}
	var names []string
	for _, ent := range entries {
		name := ent.Name()
		if strings.HasPrefix(name, prefix) {
			names = append(names, name)
		}
	}
	if len(names) <= keep {
		return
	}
	sort.Slice(names, func(i, j int) bool {
		return names[i] > names[j]
	})
	for _, name := range names[keep:] {
		full := path.Join(dir, name)
		if config.IsDangerousRemotePath(full) {
			continue
		}
		if err := u.sftpClient.RemoveAll(full); err == nil {
			emit(fmt.Sprintf("自动清理历史备份: %s", full))
		}
	}
}

// RestoreBackupContext 将此前备份无损恢复回原目标路径，并将被替换的当前版本保留为可逆快照返回（支持二次回滚/前滚）
func (u *SFTPUploader) RestoreBackupContext(ctx context.Context, targetPath, backupPath string, emit func(string)) (*BackupRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("回滚被中止 (canceled): %w", err)
	}
	if config.IsDangerousRemotePath(targetPath) || config.IsDangerousRemotePath(backupPath) {
		return nil, fmt.Errorf("拒绝回滚高危远端路径 (%q <- %q)", targetPath, backupPath)
	}
	target := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(targetPath), "\\", "/"), "/")
	backup := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(backupPath), "\\", "/"), "/")
	if _, err := u.sftpClient.Stat(backup); err != nil {
		return nil, fmt.Errorf("远端备份 %q 不存在或不可访问: %w", backup, err)
	}

	var preRollback string
	var preIsDir bool
	if targetStat, err := u.sftpClient.Stat(target); err == nil {
		preIsDir = targetStat.IsDir()
		preRollback = fmt.Sprintf("%s.bak.pre-rollback-%s", target, strings.ReplaceAll(time.Now().Format("20060102-150405.000"), ".", "-"))
		if emit != nil {
			emit(fmt.Sprintf("保留当前版本快照（可二次回滚/前滚）: %s -> %s", target, preRollback))
		}
		if rErr := u.sftpClient.Rename(target, preRollback); rErr != nil {
			return nil, fmt.Errorf("暂存当前目标 %q 失败: %w", target, rErr)
		}
	}

	if emit != nil {
		emit(fmt.Sprintf("正在回滚恢复备份: %s -> %s", backup, target))
	}
	if err := u.sftpClient.Rename(backup, target); err != nil {
		if preRollback != "" {
			_ = u.sftpClient.Rename(preRollback, target)
		}
		return nil, fmt.Errorf("恢复备份 %q 到 %q 失败: %w", backup, target, err)
	}
	u.invalidateDirCache(target)
	if preRollback != "" {
		return &BackupRecord{
			TargetPath: target,
			BackupPath: preRollback,
			IsDir:      preIsDir,
		}, nil
	}
	return nil, nil
}

func (u *SFTPUploader) cleanRemoteIfExists(remoteTarget string, emit func(string)) error {
	if config.IsDangerousRemotePath(remoteTarget) {
		return fmt.Errorf("拒绝清理高危远端路径 %q", remoteTarget)
	}
	target := strings.TrimRight(remoteTarget, "/")
	if target == "" {
		return nil
	}
	if _, err := u.sftpClient.Stat(target); err != nil {
		if os.IsNotExist(err) {
			// 首次发布远端目录尚未存在时跳过清理，避免误报失败
			return nil
		}
		return fmt.Errorf("检查远端清理目录 %q 失败: %w", target, err)
	}
	emit(fmt.Sprintf("正在清理远端目标: %s", target))
	if err := u.sftpClient.RemoveAll(target); err != nil {
		return fmt.Errorf("清理远端目标 %q 失败: %w", target, err)
	}
	u.invalidateDirCache(target)
	return nil
}

func resolveLocalSources(localPath, baseWorkDir string) ([]string, error) {
	p := strings.TrimSpace(localPath)
	if p == "" {
		return nil, fmt.Errorf("本地上传路径不能为空")
	}
	if !filepath.IsAbs(p) && strings.TrimSpace(baseWorkDir) != "" {
		p = filepath.Join(baseWorkDir, p)
	}

	if strings.ContainsAny(p, "*?[") {
		matches, err := filepath.Glob(p)
		if err != nil {
			return nil, fmt.Errorf("路径通配符 %q 语法无效: %w", localPath, err)
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("未找到匹配 %q 的本地文件（请确认是否已先打包构建）", p)
		}
		sort.Strings(matches)
		return matches, nil
	}

	if _, err := os.Stat(p); err != nil {
		return nil, fmt.Errorf("本地路径 %q 不存在或不可访问: %w", p, err)
	}
	return []string{p}, nil
}

func calcSourcesTotalBytes(sources []string, exclude []string) (int64, error) {
	var total int64
	for _, src := range sources {
		fi, err := os.Stat(src)
		if err != nil {
			return 0, err
		}
		if !fi.IsDir() {
			total += fi.Size()
			continue
		}
		err = filepath.WalkDir(src, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if p == src {
				return nil
			}
			if shouldExclude(d.Name(), exclude) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.IsDir() {
				if info, err := d.Info(); err == nil {
					total += info.Size()
				}
			}
			return nil
		})
		if err != nil {
			return 0, err
		}
	}
	return total, nil
}

func (u *SFTPUploader) uploadDirArchiveContext(ctx context.Context, localDir, remoteDir string, excludePatterns []string, stallTimeoutSec int, onProgress func(UploadProgress), emit func(string)) (*UploadStats, error) {
	if u.sshClient == nil {
		return nil, fmt.Errorf("压缩打包上传需要有效的 SSH 会话")
	}
	startTime := time.Now()
	tmpFile, err := os.CreateTemp("", "easydeploy-pkg-*.tar.gz")
	if err != nil {
		return nil, fmt.Errorf("创建本地临时压缩包失败: %w", err)
	}
	tmpLocal := tmpFile.Name()
	defer os.Remove(tmpLocal)

	emit(fmt.Sprintf("正在打包目录为 tar.gz: %s", localDir))
	fileCnt, rawBytes, err := packDirectoryTarGz(ctx, localDir, excludePatterns, tmpFile)
	if closeErr := tmpFile.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}

	fi, err := os.Stat(tmpLocal)
	if err != nil {
		return nil, fmt.Errorf("读取打包产物信息失败: %w", err)
	}
	archiveSize := fi.Size()
	if config.IsDangerousRemotePath(remoteDir) {
		return nil, fmt.Errorf("拒绝向高危远端路径 %q 解压发布包", remoteDir)
	}
	cleanRemoteDir := path.Clean(strings.ReplaceAll(strings.TrimSpace(remoteDir), "\\", "/"))
	if err := u.ensureRemoteDir(cleanRemoteDir); err != nil {
		return nil, fmt.Errorf("创建远端目录 %q 失败: %w", cleanRemoteDir, err)
	}

	tmpRemote := path.Join(cleanRemoteDir, fmt.Sprintf(".easydeploy-pkg-%d.tar.gz", time.Now().UnixNano()))
	defer func() { _ = u.sftpClient.Remove(tmpRemote) }()

	emit(fmt.Sprintf("正在上传压缩包 (%d 个文件，原大小 %s -> 压缩后 %s) -> %s", fileCnt, formatBytes(rawBytes), formatBytes(archiveSize), cleanRemoteDir))
	tracker := &progressTracker{
		total:     archiveSize,
		startTime: startTime,
		onUpdate:  onProgress,
	}
	pkgStats := &UploadStats{}
	transferCtx, stopWatchdog, stalled := withStallWatchdog(ctx, stallTimeoutSec, tracker)
	defer stopWatchdog()
	if err := u.uploadFileContext(transferCtx, tmpLocal, tmpRemote, false, "", "", pkgStats, tracker); err != nil {
		if stalled.Load() {
			return nil, fmt.Errorf("压缩包上传停滞超过 %ds，已自动中止: %w", stallTimeoutSec, err)
		}
		return nil, err
	}
	tracker.finish()

	emit("正在远端解压发布包...")
	extractCmd := fmt.Sprintf("mkdir -p %s && tar -xzf %s -C %s", shellSingleQuote(cleanRemoteDir), shellSingleQuote(tmpRemote), shellSingleQuote(cleanRemoteDir))
	if err := u.sshClient.ExecuteRemoteCommandWithOptions(ctx, extractCmd, false, func(line string) { emit(line) }); err != nil {
		return nil, fmt.Errorf("远端解压发布包失败: %w", err)
	}

	dur := time.Since(startTime)
	emit(fmt.Sprintf("压缩包发布完成：共 %d 个文件 (传输 %s)，耗时 %v", fileCnt, formatBytes(archiveSize), dur.Round(time.Millisecond)))
	return &UploadStats{
		TotalFiles: fileCnt,
		TotalBytes: archiveSize,
		Duration:   dur,
	}, nil
}

func packDirectoryTarGz(ctx context.Context, localDir string, excludePatterns []string, dst io.Writer) (int, int64, error) {
	gw := gzip.NewWriter(dst)
	tw := tar.NewWriter(gw)
	var fileCnt int
	var rawBytes int64

	walkErr := filepath.WalkDir(localDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("打包被中止 (canceled): %w", ctxErr)
		}
		if p == localDir {
			return nil
		}
		name := d.Name()
		if shouldExclude(name, excludePatterns) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(localDir, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			hdr, err := tar.FileInfoHeader(info, "")
			if err != nil {
				return err
			}
			hdr.Name = relSlash + "/"
			return tw.WriteHeader(hdr)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = relSlash
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		n, copyErr := io.Copy(tw, f)
		_ = f.Close()
		if copyErr != nil {
			return copyErr
		}
		fileCnt++
		rawBytes += n
		return nil
	})
	if closeErr := tw.Close(); walkErr == nil && closeErr != nil {
		walkErr = closeErr
	}
	if closeErr := gw.Close(); walkErr == nil && closeErr != nil {
		walkErr = closeErr
	}
	return fileCnt, rawBytes, walkErr
}

func (u *SFTPUploader) uploadDirContext(ctx context.Context, localDir, remoteDir string, excludePatterns []string, incremental bool, remoteHashes map[string]string, overwriteBackupRoot, rootRemoteDir string, stats *UploadStats, tracker *progressTracker, emit func(string)) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("上传被中止 (canceled): %w", err)
	}
	if err := u.ensureRemoteDir(remoteDir); err != nil {
		return fmt.Errorf("创建远端目录 %q 失败: %w", remoteDir, err)
	}

	entries, err := os.ReadDir(localDir)
	if err != nil {
		return fmt.Errorf("读取本地目录 %q 失败: %w", localDir, err)
	}

	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("上传被中止 (canceled): %w", err)
		}
		name := entry.Name()
		if shouldExclude(name, excludePatterns) {
			continue
		}
		localSub := filepath.Join(localDir, name)
		remoteSub := path.Join(remoteDir, name)
		if entry.IsDir() {
			if err := u.uploadDirContext(ctx, localSub, remoteSub, excludePatterns, incremental, remoteHashes, overwriteBackupRoot, rootRemoteDir, stats, tracker, emit); err != nil {
				return err
			}
		} else {
			relPath := strings.TrimPrefix(strings.TrimPrefix(remoteSub, rootRemoteDir), "/")
			expectedHash := ""
			if remoteHashes != nil {
				expectedHash = remoteHashes[relPath]
			}
			overwriteBakPath := ""
			if overwriteBackupRoot != "" && relPath != "" {
				overwriteBakPath = path.Join(overwriteBackupRoot, relPath)
			}
			if err := u.uploadFileContext(ctx, localSub, remoteSub, incremental, expectedHash, overwriteBakPath, stats, tracker); err != nil {
				return err
			}
		}
	}
	return nil
}

func (u *SFTPUploader) uploadFileContext(ctx context.Context, localFilePath, remoteFilePath string, incremental bool, expectedRemoteSHA256, overwriteBackupPath string, stats *UploadStats, tracker *progressTracker) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("上传被中止 (canceled): %w", err)
	}

	remoteDir := path.Dir(remoteFilePath)
	if err := u.ensureRemoteDir(remoteDir); err != nil {
		return fmt.Errorf("创建远端父目录 %q 失败: %w", remoteDir, err)
	}

	srcFile, err := os.Open(localFilePath)
	if err != nil {
		return fmt.Errorf("打开本地文件 %q 失败: %w", localFilePath, err)
	}
	defer srcFile.Close()

	srcStat, err := srcFile.Stat()
	if err != nil {
		return fmt.Errorf("读取文件信息 %q 失败: %w", localFilePath, err)
	}

	var origPerm os.FileMode
	hasExisting := false
	if existingInfo, statErr := u.sftpClient.Stat(remoteFilePath); statErr == nil && !existingInfo.IsDir() {
		origPerm = existingInfo.Mode().Perm()
		hasExisting = true
		if incremental {
			if expectedRemoteSHA256 != "" {
				if localHash, hErr := computeLocalFileSHA256(localFilePath); hErr == nil && localHash == expectedRemoteSHA256 {
					tracker.add(srcStat.Size(), filepath.Base(localFilePath))
					stats.SkippedFiles++
					return nil
				}
			} else if existingInfo.Size() == srcStat.Size() && existingInfo.ModTime().Unix() >= srcStat.ModTime().Unix() {
				tracker.add(srcStat.Size(), filepath.Base(localFilePath))
				stats.SkippedFiles++
				return nil
			}
		}
		if overwriteBackupPath != "" && !config.IsDangerousRemotePath(overwriteBackupPath) {
			if mkErr := u.ensureRemoteDir(path.Dir(overwriteBackupPath)); mkErr == nil {
				_ = u.sftpClient.Rename(remoteFilePath, overwriteBackupPath)
			}
		}
	}

	tmpRemotePath := path.Join(remoteDir, fmt.Sprintf(".%s.easydeploy.tmp.%d", path.Base(remoteFilePath), time.Now().UnixNano()))
	dstFile, err := u.sftpClient.Create(tmpRemotePath)
	if err != nil {
		return fmt.Errorf("创建远端临时文件 %q 失败: %w", tmpRemotePath, err)
	}
	dstClosed := false
	cleanedTmp := false
	cleanupTmp := func() {
		if !cleanedTmp {
			cleanedTmp = true
			_ = u.sftpClient.Remove(tmpRemotePath)
		}
	}
	defer func() {
		if !dstClosed {
			_ = dstFile.Close()
		}
		if !cleanedTmp {
			cleanupTmp()
		}
	}()

	stopWatch := context.AfterFunc(ctx, func() {
		_ = srcFile.Close()
		_ = dstFile.Close()
	})
	defer stopWatch()

	buf := make([]byte, 64*1024)
	fileName := filepath.Base(localFilePath)
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("上传被中止 (canceled): %w", err)
		}
		nr, rErr := srcFile.Read(buf)
		if nr > 0 {
			nw, wErr := dstFile.Write(buf[:nr])
			if nw > 0 {
				written += int64(nw)
				tracker.add(int64(nw), fileName)
			}
			if wErr != nil {
				if ctx.Err() != nil {
					return fmt.Errorf("上传被中止 (canceled): %w", ctx.Err())
				}
				return fmt.Errorf("写入远端临时文件 %q 失败: %w", tmpRemotePath, wErr)
			}
			if nr != nw {
				return fmt.Errorf("写入远端临时文件 %q 长度不一致", tmpRemotePath)
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("上传被中止 (canceled): %w", ctx.Err())
			}
			return fmt.Errorf("读取本地文件 %q 失败: %w", localFilePath, rErr)
		}
	}

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("上传被中止 (canceled): %w", err)
	}
	stopWatch()
	dstClosed = true
	if err := dstFile.Close(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("上传被中止 (canceled): %w", ctx.Err())
		}
		return fmt.Errorf("关闭/刷盘远端临时文件 %q 失败: %w", tmpRemotePath, err)
	}

	perm := resolveRemoteFilePerm(remoteFilePath, srcStat.Mode().Perm(), origPerm, hasExisting)
	_ = u.sftpClient.Chmod(tmpRemotePath, perm)

	if err := u.atomicReplaceRemoteFile(tmpRemotePath, remoteFilePath); err != nil {
		return fmt.Errorf("原子替换远端文件 %q 失败: %w", remoteFilePath, err)
	}
	_ = u.sftpClient.Chtimes(remoteFilePath, srcStat.ModTime(), srcStat.ModTime())
	cleanedTmp = true

	stats.TotalFiles++
	stats.TotalBytes += written
	return nil
}

func resolveRemoteFilePerm(remoteFilePath string, srcPerm, existingRemotePerm os.FileMode, hasExisting bool) os.FileMode {
	if hasExisting && existingRemotePerm != 0 {
		return existingRemotePerm
	}
	if strings.EqualFold(path.Ext(remoteFilePath), ".sh") {
		return 0755
	}
	perm := srcPerm & 0755
	if perm == 0 {
		return 0644
	}
	return perm
}

func (u *SFTPUploader) atomicReplaceRemoteFile(tmpPath, targetPath string) error {
	if err := u.sftpClient.PosixRename(tmpPath, targetPath); err == nil {
		return nil
	}
	if err := u.sftpClient.Rename(tmpPath, targetPath); err == nil {
		return nil
	}
	// 部分 SFTP 服务端 Rename 不支持覆盖已存在目标，先删除再重命名
	_ = u.sftpClient.Remove(targetPath)
	return u.sftpClient.Rename(tmpPath, targetPath)
}

type progressTracker struct {
	total        int64
	transferred  int64
	startTime    time.Time
	lastEmit     time.Time
	lastActivity atomic.Int64
	onUpdate     func(UploadProgress)
}

func (p *progressTracker) touch() {
	p.lastActivity.Store(time.Now().UnixNano())
}

func (p *progressTracker) lastActivityTime() time.Time {
	ns := p.lastActivity.Load()
	if ns == 0 {
		if !p.startTime.IsZero() {
			return p.startTime
		}
		return time.Now()
	}
	return time.Unix(0, ns)
}

func (p *progressTracker) add(delta int64, file string) {
	p.transferred += delta
	p.touch()
	if p.onUpdate == nil {
		return
	}
	now := time.Now()
	if !p.lastEmit.IsZero() && now.Sub(p.lastEmit) < 150*time.Millisecond {
		return
	}
	p.lastEmit = now
	p.emit(file)
}

func withStallWatchdog(parent context.Context, stallTimeoutSec int, tracker *progressTracker) (context.Context, func(), *atomic.Bool) {
	stalled := &atomic.Bool{}
	if stallTimeoutSec <= 0 || tracker == nil {
		return parent, func() {}, stalled
	}
	tracker.touch()
	ctx, cancel := context.WithCancel(parent)
	limit := time.Duration(stallTimeoutSec) * time.Second
	interval := limit / 3
	if interval > 5*time.Second {
		interval = 5 * time.Second
	}
	if interval < 200*time.Millisecond {
		interval = 200 * time.Millisecond
	}
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				if time.Since(tracker.lastActivityTime()) >= limit {
					stalled.Store(true)
					cancel()
					return
				}
			}
		}
	}()
	stop := func() {
		select {
		case <-done:
		default:
			close(done)
		}
		cancel()
	}
	return ctx, stop, stalled
}

func computeLocalFileSHA256(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (p *progressTracker) finish() {
	if p.onUpdate == nil {
		return
	}
	p.emit("")
}

func (p *progressTracker) emit(file string) {
	elapsed := time.Since(p.startTime).Seconds()
	var speed float64
	if elapsed > 0.01 {
		speed = float64(p.transferred) / elapsed
	}
	var pct float64
	if p.total > 0 {
		pct = float64(p.transferred) / float64(p.total) * 100
		if pct > 100 {
			pct = 100
		}
	} else {
		pct = 100
	}
	p.onUpdate(UploadProgress{
		Transferred: p.transferred,
		Total:       p.total,
		Percent:     pct,
		SpeedBps:    speed,
		CurrentFile: file,
	})
}

func shouldExclude(name string, patterns []string) bool {
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		if name == pattern {
			return true
		}
		if matched, _ := filepath.Match(pattern, name); matched {
			return true
		}
	}
	return false
}

func formatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}
