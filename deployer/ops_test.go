package deployer

import (
	"strings"
	"testing"

	"multi-service-deploy/config"
)

func TestBuildLogStreamCommandSafetyAndModes(t *testing.T) {
	cmd, err := BuildLogStreamCommand(config.LogSourceConfig{
		Mode:   config.LogModeFile,
		Target: "/var/log/app/my app.log",
		Lines:  100,
	})
	if err != nil {
		t.Fatalf("file 模式构造失败: %v", err)
	}
	if !strings.HasPrefix(cmd, "exec tail -n 100 -F ") || !strings.Contains(cmd, "'/var/log/app/my app.log'") {
		t.Fatalf("file 模式命令异常: %q", cmd)
	}

	cmdSys, err := BuildLogStreamCommand(config.LogSourceConfig{
		Mode:   config.LogModeSystemd,
		Target: "order-api.service",
		Lines:  5000, // 应被钳制到 2000
	})
	if err != nil || !strings.Contains(cmdSys, "exec journalctl -u 'order-api.service' -n 2000 -f") {
		t.Fatalf("systemd 模式命令异常: err=%v cmd=%q", err, cmdSys)
	}

	cmdDoc, err := BuildLogStreamCommand(config.LogSourceConfig{
		Mode:   config.LogModeDocker,
		Target: "web-nginx",
	})
	if err != nil || !strings.Contains(cmdDoc, "exec docker logs --tail 200 -f 'web-nginx'") {
		t.Fatalf("docker 模式命令异常: err=%v cmd=%q", err, cmdDoc)
	}

	// 非法模式拒绝
	if _, err := BuildLogStreamCommand(config.LogSourceConfig{Mode: "evil", Target: "x"}); err == nil {
		t.Fatalf("期望拒绝非法模式")
	}
}

func TestParseHostPulseOutput(t *testing.T) {
	raw := `===OS===
Ubuntu 22.04.4 LTS
===UPTIME===
up 12 days, 3 hours
===LOAD===
0.42 0.38 0.31
===CPU===
8
===MEM===
16384 8192
===DISK===
/	100G	45G	55G	45%
/data	500G	440G	60G	88%
===PORTS===
tcp	0.0.0.0:8080	users:(("java",pid=1234,fd=10))
tcp	127.0.0.1:3306	users:(("mysqld",pid=998,fd=22))
`
	var res HostPulseResult
	ParseHostPulseOutput(raw, &res)

	if res.OS != "Ubuntu 22.04.4 LTS" || res.CPUCores != 8 || res.MemPercent != 50 {
		t.Fatalf("基础字段解析异常: %+v", res)
	}
	if len(res.Disks) != 2 || res.Disks[1].Mount != "/data" || res.Disks[1].UsePercent != 88 {
		t.Fatalf("磁盘解析异常: %+v", res.Disks)
	}
	if len(res.ListeningPorts) != 2 || res.ListeningPorts[0].Port != "8080" {
		t.Fatalf("监听端口解析异常: %+v", res.ListeningPorts)
	}
}
