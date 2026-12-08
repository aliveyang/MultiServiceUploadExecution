package deployer

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"multi-service-deploy/config"

	"golang.org/x/crypto/ssh"
)

const (
	// RemoteManagedEnvFile 远端用户家目录下的受管环境变量文件名
	RemoteManagedEnvFile = ".easydeploy_env"
	// RemoteEnvBlockBegin 远端 shell rc 文件挂载块起始标记
	RemoteEnvBlockBegin = "# >>> easydeploy env >>>"
	// RemoteEnvBlockEnd 远端 shell rc 文件挂载块结束标记
	RemoteEnvBlockEnd = "# <<< easydeploy env <<<"
	// RemoteEnvSkipGuardVar 探测基准外部环境时跳过托管文件的守卫变量名
	RemoteEnvSkipGuardVar = "__EASYDEPLOY_SKIP_MANAGED_ENV"

	// EnvSourceManagedAdd 由 EasyDeploy 新增的托管环境变量
	EnvSourceManagedAdd = "managed_add"
	// EnvSourceManagedOverride 由 EasyDeploy 覆盖外部继承值的托管环境变量
	EnvSourceManagedOverride = "managed_override"
	// EnvSourceManagedUnset 由 EasyDeploy 显式屏蔽（unset）的外部继承变量
	EnvSourceManagedUnset = "managed_unset"
	// EnvSourceInherited 来自系统或用户原有 shell 配置的外部继承变量
	EnvSourceInherited = "inherited"
)

const maxRemoteScriptOutputBytes = 4 * 1024 * 1024

var envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

var protectedEnvKeys = map[string]bool{
	"HOME":            true,
	"USER":            true,
	"LOGNAME":         true,
	"SHELL":           true,
	"PATH":            true,
	"PWD":             true,
	"OLDPWD":          true,
	"UID":             true,
	"EUID":            true,
	"TERM":            true,
	"SHLVL":           true,
	"IFS":             true,
	"_":               true,
	"MAIL":            true,
	"XDG_RUNTIME_DIR": true,
}

var sensitiveKeyMarkers = []string{
	"PASS",
	"SECRET",
	"TOKEN",
	"AUTH",
	"CREDENTIAL",
	"PRIVATE",
	"CERT",
	"SIGNING",
	"APIKEY",
	"_KEY",
	"KEY_",
}

var scriptSeq atomic.Uint64

// RemoteEnvItem 单条远端用户级环境变量视图项
type RemoteEnvItem struct {
	Key            string `json:"key"`
	Value          string `json:"value"`
	Source         string `json:"source"`
	InheritedValue string `json:"inheritedValue,omitempty"`
	HasInherited   bool   `json:"hasInherited,omitempty"`
	Protected      bool   `json:"protected,omitempty"`
	Sensitive      bool   `json:"sensitive,omitempty"`
}

// RemoteEnvSnapshot 远端登录用户的当前环境变量快照
type RemoteEnvSnapshot struct {
	Home         string          `json:"home"`
	User         string          `json:"user"`
	Shell        string          `json:"shell"`
	ManagedFile  string          `json:"managedFile"`
	MountedFiles []string        `json:"mountedFiles"`
	Items        []RemoteEnvItem `json:"items"`
}

// RemoteEnvApplyRequest 远端用户级环境变量调整请求（支持增量变更与全量替换）
type RemoteEnvApplyRequest struct {
	Set     map[string]string `json:"set,omitempty"`
	Unset   []string          `json:"unset,omitempty"`
	Remove  []string          `json:"remove,omitempty"`
	Replace bool              `json:"replace,omitempty"`
}

// ValidateEnvKey 校验 POSIX 环境变量名合法性并阻断内部保留键
func ValidateEnvKey(key string) error {
	if !envKeyPattern.MatchString(key) {
		return fmt.Errorf("环境变量名 %q 不合法（仅支持字母、数字与下划线，且不能以数字开头）", key)
	}
	if key == RemoteEnvSkipGuardVar || key == "__f" {
		return fmt.Errorf("环境变量名 %q 为内部保留变量，禁止修改", key)
	}
	return nil
}

// ValidateEnvValue 校验环境变量值是否包含不安全的控制字符（NUL/CR/LF）
func ValidateEnvValue(val string) error {
	if strings.ContainsRune(val, '\x00') {
		return fmt.Errorf("环境变量值不能包含 NUL 空字符")
	}
	if strings.ContainsAny(val, "\r\n") {
		return fmt.Errorf("环境变量值暂不支持包含换行符")
	}
	return nil
}

// IsProtectedEnvKey 判断变量是否属于受保护系统核心变量（禁止 unset，但允许按需覆盖如 PATH）
func IsProtectedEnvKey(key string) bool {
	if protectedEnvKeys[key] {
		return true
	}
	return strings.HasPrefix(key, "SSH_")
}

// IsSensitiveEnvKey 判断环境变量名是否属于常见凭据/密钥类敏感键
func IsSensitiveEnvKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" || upper == "PWD" || upper == "OLDPWD" {
		return false
	}
	if upper == "KEY" || strings.HasSuffix(upper, "KEY") {
		// 常见公钥/状态键如 PUBLIC_KEY 仍按敏感键默认掩码，前端支持显隐切换
		return true
	}
	for _, marker := range sensitiveKeyMarkers {
		if strings.Contains(upper, marker) {
			return true
		}
	}
	return false
}

// ValidateRemoteEnvApplyRequest 校验远端环境变量修改请求
func ValidateRemoteEnvApplyRequest(req RemoteEnvApplyRequest) error {
	if req.Replace {
		if len(req.Remove) > 0 {
			return fmt.Errorf("完全同步模式不支持同时传入 remove 列表")
		}
	} else if len(req.Set) == 0 && len(req.Unset) == 0 && len(req.Remove) == 0 {
		return fmt.Errorf("未提交任何环境变量变更")
	}

	seen := make(map[string]string, len(req.Set)+len(req.Unset)+len(req.Remove))
	for k, v := range req.Set {
		if err := ValidateEnvKey(k); err != nil {
			return err
		}
		if err := ValidateEnvValue(v); err != nil {
			return fmt.Errorf("变量 %s 的值不合法: %w", k, err)
		}
		seen[k] = "set"
	}
	for _, k := range req.Unset {
		if err := ValidateEnvKey(k); err != nil {
			return err
		}
		if IsProtectedEnvKey(k) {
			return fmt.Errorf("系统核心变量 %s 受保护，禁止执行 unset 屏蔽", k)
		}
		if prev, exists := seen[k]; exists {
			return fmt.Errorf("变量 %s 在同一请求中存在冲突操作 (%s 与 unset)", k, prev)
		}
		seen[k] = "unset"
	}
	for _, k := range req.Remove {
		if err := ValidateEnvKey(k); err != nil {
			return err
		}
		if prev, exists := seen[k]; exists {
			return fmt.Errorf("变量 %s 在同一请求中存在冲突操作 (%s 与 remove)", k, prev)
		}
		seen[k] = "remove"
	}
	return nil
}

// QuotePOSIXSingle 按 POSIX 单引号字面量规则转义字符串（零展开、零命令注入）
func QuotePOSIXSingle(val string) string {
	return "'" + strings.ReplaceAll(val, "'", `'\''`) + "'"
}

func unquotePOSIXSingle(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if len(s) < 2 || s[0] != '\'' || s[len(s)-1] != '\'' {
		return "", fmt.Errorf("不支持的引号格式")
	}
	var b strings.Builder
	b.Grow(len(s))
	inner := s[1 : len(s)-1]
	for i := 0; i < len(inner); {
		if inner[i] == '\'' {
			if strings.HasPrefix(inner[i:], `'\''`) {
				b.WriteByte('\'')
				i += 4
				continue
			}
			return "", fmt.Errorf("单引号字面量格式错误")
		}
		b.WriteByte(inner[i])
		i++
	}
	return b.String(), nil
}

// RenderManagedEnvFile 渲染受管文件 ~/.easydeploy_env 内容（键名排序，严格单引号字面量）
func RenderManagedEnvFile(exports map[string]string, unsets []string) (string, error) {
	exportKeys := make([]string, 0, len(exports))
	unsetSet := make(map[string]bool, len(unsets))
	for _, k := range unsets {
		if err := ValidateEnvKey(k); err != nil {
			return "", err
		}
		if IsProtectedEnvKey(k) {
			return "", fmt.Errorf("系统核心变量 %s 受保护，禁止执行 unset 屏蔽", k)
		}
		unsetSet[k] = true
	}
	for k, v := range exports {
		if err := ValidateEnvKey(k); err != nil {
			return "", err
		}
		if err := ValidateEnvValue(v); err != nil {
			return "", fmt.Errorf("变量 %s 的值不合法: %w", k, err)
		}
		if unsetSet[k] {
			return "", fmt.Errorf("变量 %s 不能同时存在于导出与屏蔽列表中", k)
		}
		exportKeys = append(exportKeys, k)
	}
	sort.Strings(exportKeys)

	unsetKeys := make([]string, 0, len(unsetSet))
	for k := range unsetSet {
		unsetKeys = append(unsetKeys, k)
	}
	sort.Strings(unsetKeys)

	var b strings.Builder
	b.WriteString("# Managed by EasyDeploy - DO NOT EDIT MANUALLY\n")
	for _, k := range exportKeys {
		b.WriteString("export ")
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(QuotePOSIXSingle(exports[k]))
		b.WriteByte('\n')
	}
	for _, k := range unsetKeys {
		b.WriteString("unset ")
		b.WriteString(k)
		b.WriteByte('\n')
	}
	return b.String(), nil
}

// ParseManagedEnvFile 无损解析 ~/.easydeploy_env 中的 export 与 unset 声明
func ParseManagedEnvFile(content string) (map[string]string, map[string]bool, error) {
	exports := make(map[string]string)
	unsets := make(map[string]bool)

	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	for idx, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") || strings.HasPrefix(line, "export\t") {
			expr := strings.TrimSpace(line[6:])
			k, v, ok := strings.Cut(expr, "=")
			if !ok {
				return nil, nil, fmt.Errorf("第 %d 行 export 语法无效", idx+1)
			}
			k = strings.TrimSpace(k)
			if err := ValidateEnvKey(k); err != nil {
				return nil, nil, fmt.Errorf("第 %d 行: %w", idx+1, err)
			}
			val, err := unquotePOSIXSingle(v)
			if err != nil {
				return nil, nil, fmt.Errorf("第 %d 行变量 %s 解析失败: %w", idx+1, k, err)
			}
			delete(unsets, k)
			exports[k] = val
			continue
		}
		if strings.HasPrefix(line, "unset ") || strings.HasPrefix(line, "unset\t") {
			k := strings.TrimSpace(line[5:])
			if err := ValidateEnvKey(k); err != nil {
				return nil, nil, fmt.Errorf("第 %d 行: %w", idx+1, err)
			}
			delete(exports, k)
			unsets[k] = true
			continue
		}
		return nil, nil, fmt.Errorf("第 %d 行包含未受支持的声明", idx+1)
	}
	return exports, unsets, nil
}

// ParseEnvDump 解析远端 env -0（或换行分隔 env）输出为键值表
func ParseEnvDump(data []byte, nulDelimited bool) map[string]string {
	out := make(map[string]string)
	if len(data) == 0 {
		return out
	}
	var sep byte = '\n'
	if nulDelimited {
		sep = 0
	}
	chunks := bytes.Split(data, []byte{sep})
	for _, chunk := range chunks {
		if !nulDelimited {
			chunk = bytes.TrimSuffix(chunk, []byte{'\r'})
		}
		if len(chunk) == 0 {
			continue
		}
		eq := bytes.IndexByte(chunk, '=')
		if eq <= 0 {
			continue
		}
		k := string(chunk[:eq])
		if k == RemoteEnvSkipGuardVar || k == "_" || k == "__f" || !envKeyPattern.MatchString(k) {
			continue
		}
		out[k] = decodeConsoleBytes(chunk[eq+1:])
	}
	return out
}

// BuildRemoteEnvSnapshot 合并基准环境、生效环境与托管文件，构造完整环境变量视图
func BuildRemoteEnvSnapshot(home, user, shell string, mountedFiles []string, baseEnv, effectiveEnv, managedExports map[string]string, managedUnsets map[string]bool) *RemoteEnvSnapshot {
	if mountedFiles == nil {
		mountedFiles = []string{}
	}
	keySet := make(map[string]bool, len(baseEnv)+len(effectiveEnv)+len(managedExports)+len(managedUnsets))
	for k := range baseEnv {
		keySet[k] = true
	}
	for k := range effectiveEnv {
		keySet[k] = true
	}
	for k := range managedExports {
		keySet[k] = true
	}
	for k := range managedUnsets {
		keySet[k] = true
	}

	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		if k == RemoteEnvSkipGuardVar || k == "_" || k == "__f" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	items := make([]RemoteEnvItem, 0, len(keys))
	for _, k := range keys {
		baseVal, hasBase := baseEnv[k]
		effVal, hasEff := effectiveEnv[k]
		mVal, isManagedExport := managedExports[k]
		isManagedUnset := managedUnsets[k]

		item := RemoteEnvItem{
			Key:       k,
			Protected: IsProtectedEnvKey(k),
			Sensitive: IsSensitiveEnvKey(k),
		}

		switch {
		case isManagedUnset:
			item.Source = EnvSourceManagedUnset
			item.Value = ""
			if hasBase {
				item.HasInherited = true
				item.InheritedValue = baseVal
			}
		case isManagedExport:
			if hasEff {
				item.Value = effVal
			} else {
				item.Value = mVal
			}
			if hasBase {
				item.Source = EnvSourceManagedOverride
				item.HasInherited = true
				item.InheritedValue = baseVal
			} else {
				item.Source = EnvSourceManagedAdd
			}
		default:
			if !hasEff {
				continue
			}
			item.Source = EnvSourceInherited
			item.Value = effVal
			item.HasInherited = true
			item.InheritedValue = effVal
		}
		items = append(items, item)
	}

	managedFile := "~/.easydeploy_env"
	if strings.TrimSpace(home) != "" {
		managedFile = strings.TrimRight(home, "/") + "/" + RemoteManagedEnvFile
	}

	return &RemoteEnvSnapshot{
		Home:         home,
		User:         user,
		Shell:        shell,
		ManagedFile:  managedFile,
		MountedFiles: mountedFiles,
		Items:        items,
	}
}

func randomTokenHex(nBytes int) string {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err == nil {
		return hex.EncodeToString(buf)
	}
	return strconv.FormatUint(scriptSeq.Add(1), 16)
}

func buildProbeScript(boundary string) string {
	return fmt.Sprintf(`set +e
if [ -z "${HOME:-}" ] || [ ! -d "$HOME" ]; then
  echo "ERR:HOME_UNAVAILABLE" >&2
  exit 21
fi

printf '__ED_SEC_%s:META__\n'
printf 'HOME=%%s\n' "$HOME"
printf 'USER=%%s\n' "${USER:-$(id -un 2>/dev/null || true)}"
printf 'SHELL=%%s\n' "${SHELL:-}"
for __rc in "$HOME/.profile" "$HOME/.bash_profile" "$HOME/.bash_login" "$HOME/.bashrc" "$HOME/.zshrc"; do
  if [ -f "$__rc" ] && grep -Fq '%s' "$__rc" 2>/dev/null; then
    printf 'MOUNTED=%%s\n' "$__rc"
  fi
done

printf '__ED_SEC_%s:MANAGED__\n'
if [ -r "$HOME/%s" ]; then
  cat "$HOME/%s"
fi

printf '\n__ED_SEC_%s:BASE__\n'
(
  %s=1
  export %s
  for __f in /etc/profile "$HOME/.bash_profile" "$HOME/.bash_login" "$HOME/.profile"; do
    [ -r "$__f" ] && . "$__f" >/dev/null 2>&1 || true
  done
  if env -0 >/dev/null 2>&1; then
    printf 'MODE=NUL\n'
    env -0
  else
    printf 'MODE=NL\n'
    env
  fi
)

printf '\n__ED_SEC_%s:EFFECTIVE__\n'
(
  unset %s 2>/dev/null || true
  for __f in /etc/profile "$HOME/.bash_profile" "$HOME/.bash_login" "$HOME/.profile" "$HOME/%s"; do
    [ -r "$__f" ] && . "$__f" >/dev/null 2>&1 || true
  done
  if env -0 >/dev/null 2>&1; then
    printf 'MODE=NUL\n'
    env -0
  else
    printf 'MODE=NL\n'
    env
  fi
)
printf '\n__ED_SEC_%s:END__\n'
`,
		boundary,
		RemoteEnvBlockBegin,
		boundary, RemoteManagedEnvFile, RemoteManagedEnvFile,
		boundary, RemoteEnvSkipGuardVar, RemoteEnvSkipGuardVar,
		boundary, RemoteEnvSkipGuardVar, RemoteManagedEnvFile,
		boundary,
	)
}

func buildApplyScript(managedContent, eofDelim string) string {
	body := managedContent
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	return fmt.Sprintf(`set -eu
if [ -z "${HOME:-}" ] || [ ! -d "$HOME" ] || [ ! -w "$HOME" ]; then
  echo "ERR:HOME_NOT_WRITABLE" >&2
  exit 22
fi

__ed_tmp_env=$(mktemp "$HOME/%s.tmp.XXXXXX" 2>/dev/null || printf '%%s/%s.tmp.%%s' "$HOME" "$$")
__ed_cleanup() {
  rm -f "${__ed_tmp_env:-}" "${__ed_tmp_rc:-}" 2>/dev/null || true
}
trap __ed_cleanup EXIT INT TERM

cat <<'%s' > "$__ed_tmp_env"
%s%s
chmod 600 "$__ed_tmp_env" 2>/dev/null || true
if ! sh -n "$__ed_tmp_env" >/dev/null 2>&1; then
  echo "ERR:SYNTAX_CHECK_FAILED" >&2
  exit 23
fi
mv -f "$__ed_tmp_env" "$HOME/%s"
__ed_tmp_env=""

__ed_mount_rc() {
  __rc="$1"
  __create="$2"
  if [ ! -f "$__rc" ]; then
    if [ "$__create" = "1" ]; then
      : > "$__rc"
    else
      return 0
    fi
  fi
  if grep -Fq '%s' "$__rc" 2>/dev/null; then
    return 0
  fi
  __ed_tmp_rc=$(mktemp "${__rc}.edtmp.XXXXXX" 2>/dev/null || printf '%%s.edtmp.%%s' "$__rc" "$$")
  cp -p "$__rc" "$__ed_tmp_rc" 2>/dev/null || cp "$__rc" "$__ed_tmp_rc"
  if [ -s "$__ed_tmp_rc" ]; then
    __last_ch=$(tail -c 1 "$__ed_tmp_rc" 2>/dev/null || true)
    if [ -n "$__last_ch" ]; then
      printf '\n' >> "$__ed_tmp_rc"
    fi
  fi
  cat <<'__ED_RC_BLOCK__' >> "$__ed_tmp_rc"
%s
[ -z "${%s:-}" ] && [ -r "$HOME/%s" ] && . "$HOME/%s"
%s
__ED_RC_BLOCK__
  mv -f "$__ed_tmp_rc" "$__rc"
  __ed_tmp_rc=""
}

__ed_mount_rc "$HOME/.profile" 1
__ed_mount_rc "$HOME/.bash_profile" 0
__ed_mount_rc "$HOME/.bash_login" 0
__ed_mount_rc "$HOME/.bashrc" 0
__ed_mount_rc "$HOME/.zshrc" 0
`,
		RemoteManagedEnvFile, RemoteManagedEnvFile,
		eofDelim, body, eofDelim,
		RemoteManagedEnvFile,
		RemoteEnvBlockBegin,
		RemoteEnvBlockBegin,
		RemoteEnvSkipGuardVar, RemoteManagedEnvFile, RemoteManagedEnvFile,
		RemoteEnvBlockEnd,
	)
}

func chooseHeredocDelimiter(content string) string {
	for {
		delim := "__ED_EOF_" + randomTokenHex(8) + "__"
		if !strings.Contains(content, delim) {
			return delim
		}
	}
}

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.limit <= 0 {
		return l.buf.Write(p)
	}
	rem := l.limit - l.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			_, _ = l.buf.Write(p)
		} else {
			_, _ = l.buf.Write(p[:rem])
			l.truncated = true
		}
	} else {
		l.truncated = true
	}
	return len(p), nil
}

func (s *SSHClient) runPOSIXScript(ctx context.Context, script string) ([]byte, []byte, error) {
	if s == nil || s.client == nil {
		return nil, nil, fmt.Errorf("SSH 连接尚未初始化")
	}
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, nil, fmt.Errorf("远端环境操作超时: %w", err)
		}
		return nil, nil, fmt.Errorf("远端环境操作已取消: %w", err)
	}

	session, err := s.client.NewSession()
	if err != nil {
		return nil, nil, fmt.Errorf("创建 SSH 会话失败: %w", err)
	}
	defer session.Close()

	stdoutPipe, err := session.StdoutPipe()
	if err != nil {
		return nil, nil, fmt.Errorf("获取远端标准输出失败: %w", err)
	}
	stderrPipe, err := session.StderrPipe()
	if err != nil {
		return nil, nil, fmt.Errorf("获取远端标准错误失败: %w", err)
	}
	session.Stdin = strings.NewReader(script)

	stdoutBuf := &limitedBuffer{limit: maxRemoteScriptOutputBytes}
	stderrBuf := &limitedBuffer{limit: 64 * 1024}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(stdoutBuf, stdoutPipe)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(stderrBuf, stderrPipe)
	}()

	stopWatch := context.AfterFunc(ctx, func() {
		_ = session.Signal(ssh.SIGINT)
		_ = session.Close()
	})
	defer stopWatch()

	runErr := session.Run("sh -s")
	wg.Wait()

	if stdoutBuf.truncated {
		return nil, stderrBuf.buf.Bytes(), fmt.Errorf("远端环境变量输出超出 4MB 上限")
	}
	if runErr != nil {
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, stderrBuf.buf.Bytes(), fmt.Errorf("远端环境操作超时: %w", ctx.Err())
			}
			return nil, stderrBuf.buf.Bytes(), fmt.Errorf("远端环境操作已取消: %w", ctx.Err())
		}
		return stdoutBuf.buf.Bytes(), stderrBuf.buf.Bytes(), runErr
	}
	return stdoutBuf.buf.Bytes(), stderrBuf.buf.Bytes(), nil
}

func extractSectionBytes(raw []byte, boundary, name string) ([]byte, bool) {
	marker := []byte(fmt.Sprintf("__ED_SEC_%s:%s__\n", boundary, name))
	idx := bytes.Index(raw, marker)
	if idx < 0 {
		return nil, false
	}
	rest := raw[idx+len(marker):]
	nextPrefix := []byte(fmt.Sprintf("__ED_SEC_%s:", boundary))
	nextIdx := bytes.Index(rest, nextPrefix)
	if nextIdx < 0 {
		return rest, true
	}
	body := rest[:nextIdx]
	body = bytes.TrimSuffix(body, []byte("\n"))
	return body, true
}

func parseEnvSectionPayload(sec []byte) map[string]string {
	if bytes.HasPrefix(sec, []byte("MODE=NUL\n")) {
		return ParseEnvDump(sec[len("MODE=NUL\n"):], true)
	}
	if bytes.HasPrefix(sec, []byte("MODE=NL\n")) {
		return ParseEnvDump(sec[len("MODE=NL\n"):], false)
	}
	return ParseEnvDump(sec, false)
}

func probeRemoteEnvOnClient(ctx context.Context, client *SSHClient) (*RemoteEnvSnapshot, map[string]string, map[string]bool, error) {
	boundary := randomTokenHex(8)
	out, errOut, err := client.runPOSIXScript(ctx, buildProbeScript(boundary))
	if err != nil {
		errMsg := strings.TrimSpace(decodeConsoleBytes(errOut))
		if strings.Contains(errMsg, "HOME_UNAVAILABLE") {
			return nil, nil, nil, fmt.Errorf("远端登录用户未配置有效的 HOME 家目录")
		}
		if errMsg != "" && !strings.Contains(errMsg, "\n") && len(errMsg) < 160 {
			return nil, nil, nil, fmt.Errorf("读取远端环境变量失败（目标机器需支持 POSIX sh）: %s", errMsg)
		}
		return nil, nil, nil, fmt.Errorf("读取远端环境变量失败: %w", err)
	}

	metaSec, okMeta := extractSectionBytes(out, boundary, "META")
	managedSec, okManaged := extractSectionBytes(out, boundary, "MANAGED")
	baseSec, okBase := extractSectionBytes(out, boundary, "BASE")
	effSec, okEff := extractSectionBytes(out, boundary, "EFFECTIVE")
	if !okMeta || !okManaged || !okBase || !okEff {
		return nil, nil, nil, fmt.Errorf("远端环境探针返回格式不完整（请确认目标服务器支持 POSIX sh）")
	}

	var home, user, shell string
	mountedFiles := make([]string, 0, 5)
	for _, line := range strings.Split(strings.ReplaceAll(string(metaSec), "\r\n", "\n"), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			switch k {
			case "HOME":
				home = strings.TrimSpace(v)
			case "USER":
				user = strings.TrimSpace(v)
			case "SHELL":
				shell = strings.TrimSpace(v)
			case "MOUNTED":
				if p := strings.TrimSpace(v); p != "" {
					mountedFiles = append(mountedFiles, p)
				}
			}
		}
	}

	managedExports, managedUnsets, parseErr := ParseManagedEnvFile(decodeConsoleBytes(managedSec))
	if parseErr != nil {
		return nil, nil, nil, fmt.Errorf("解析远端 ~/%s 失败: %w", RemoteManagedEnvFile, parseErr)
	}

	baseEnv := parseEnvSectionPayload(baseSec)
	effEnv := parseEnvSectionPayload(effSec)

	snap := BuildRemoteEnvSnapshot(home, user, shell, mountedFiles, baseEnv, effEnv, managedExports, managedUnsets)
	return snap, managedExports, managedUnsets, nil
}

// FetchRemoteUserEnv 通过 SSH 实时探测远端登录用户的当前环境变量快照
func FetchRemoteUserEnv(ctx context.Context, server config.ServerConfig) (*RemoteEnvSnapshot, error) {
	client, err := NewSSHClientContext(ctx, server, nil)
	if err != nil {
		return nil, err
	}
	defer client.Close()

	snap, _, _, err := probeRemoteEnvOnClient(ctx, client)
	if err != nil {
		return nil, err
	}
	return snap, nil
}

// ApplyRemoteUserEnv 将环境变量变更原子写回远端 ~/.easydeploy_env 并幂等挂载 rc，再回读最新快照
func ApplyRemoteUserEnv(ctx context.Context, server config.ServerConfig, req RemoteEnvApplyRequest) (*RemoteEnvSnapshot, error) {
	if err := ValidateRemoteEnvApplyRequest(req); err != nil {
		return nil, err
	}

	client, err := NewSSHClientContext(ctx, server, nil)
	if err != nil {
		return nil, err
	}
	defer client.Close()

	var (
		managedExports map[string]string
		managedUnsets  map[string]bool
	)
	if req.Replace {
		managedExports = make(map[string]string, len(req.Set))
		managedUnsets = make(map[string]bool, len(req.Unset))
	} else {
		_, managedExports, managedUnsets, err = probeRemoteEnvOnClient(ctx, client)
		if err != nil {
			return nil, err
		}
		for _, k := range req.Remove {
			delete(managedExports, k)
			delete(managedUnsets, k)
		}
	}
	for _, k := range req.Unset {
		delete(managedExports, k)
		managedUnsets[k] = true
	}
	for k, v := range req.Set {
		delete(managedUnsets, k)
		managedExports[k] = v
	}

	unsetList := make([]string, 0, len(managedUnsets))
	for k := range managedUnsets {
		unsetList = append(unsetList, k)
	}
	rendered, err := RenderManagedEnvFile(managedExports, unsetList)
	if err != nil {
		return nil, err
	}

	eofDelim := chooseHeredocDelimiter(rendered)
	script := buildApplyScript(rendered, eofDelim)
	if _, errOut, err := client.runPOSIXScript(ctx, script); err != nil {
		errMsg := strings.TrimSpace(decodeConsoleBytes(errOut))
		switch {
		case strings.Contains(errMsg, "HOME_NOT_WRITABLE"):
			return nil, fmt.Errorf("远端用户家目录不可写，无法保存 ~/%s", RemoteManagedEnvFile)
		case strings.Contains(errMsg, "SYNTAX_CHECK_FAILED"):
			return nil, fmt.Errorf("生成的环境变量脚本未通过远端 sh -n 语法预检，已中止写入")
		default:
			return nil, fmt.Errorf("写入远端环境变量失败: %w", err)
		}
	}

	snap, _, _, err := probeRemoteEnvOnClient(ctx, client)
	if err != nil {
		return nil, fmt.Errorf("环境变量已写入，但回读刷新失败: %w", err)
	}
	return snap, nil
}
