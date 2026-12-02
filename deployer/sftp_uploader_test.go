package deployer

import (
	"context"
	"strings"
	"testing"

	"multi-service-deploy/logger"
)

func TestShouldExclude(t *testing.T) {
	patterns := []string{".git", "*.log", "node_modules", "temp*"}
	cases := []struct {
		name     string
		expected bool
	}{
		{".git", true},
		{"error.log", true},
		{"app.LOG", false},
		{"node_modules", true},
		{"temp_dir", true},
		{"main.go", false},
		{"build.js", false},
	}
	for _, c := range cases {
		if result := shouldExclude(c.name, patterns); result != c.expected {
			t.Errorf("shouldExclude(%q) = %v, expected %v", c.name, result, c.expected)
		}
	}
}

func TestFormatBytes(t *testing.T) {
	if formatBytes(500) != "500 B" {
		t.Errorf("unexpected 500 B format: %s", formatBytes(500))
	}
	if formatBytes(1024) != "1.00 KB" {
		t.Errorf("unexpected 1.00 KB format: %s", formatBytes(1024))
	}
	if formatBytes(1048576*2) != "2.00 MB" {
		t.Errorf("unexpected 2.00 MB format: %s", formatBytes(1048576*2))
	}
}

func TestCleanAndBackupDangerousPathRejected(t *testing.T) {
	uploader := &SFTPUploader{log: logger.NewServiceLogger("test-svc", 0)}
	tmpDir := t.TempDir()

	_, err := uploader.UploadStepContext(context.Background(), UploadStepOptions{
		LocalPath:   tmpDir,
		RemotePath:  "/etc",
		CleanRemote: true,
	})
	if err == nil || !strings.Contains(err.Error(), "高危远端路径") {
		t.Fatalf("expected dangerous path rejection for CleanRemote=/etc, got: %v", err)
	}

	_, err = uploader.UploadStepContext(context.Background(), UploadStepOptions{
		LocalPath:    tmpDir,
		RemotePath:   "../../root",
		BackupRemote: true,
	})
	if err == nil || !strings.Contains(err.Error(), "高危远端路径") {
		t.Fatalf("expected dangerous path rejection for BackupRemote=../../root, got: %v", err)
	}
}

func TestSFTPUploadContextCancellation(t *testing.T) {
	uploader := &SFTPUploader{log: logger.NewServiceLogger("test-svc", 0)}
	tmpDir := t.TempDir()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := uploader.UploadStepContext(ctx, UploadStepOptions{
		LocalPath:  tmpDir,
		RemotePath: "/opt/app",
	})
	if err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Fatalf("expected canceled error, got %v", err)
	}
}
