//go:build windows

package multipass

import (
	"testing"
	"time"
)

func TestWindowsHostResourcesWithoutExternalCommands(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	res, err := GetHostResources()
	if err != nil {
		t.Fatal(err)
	}
	if res.TotalCPUs <= 0 || res.TotalMemoryMB <= 0 || res.TotalDiskMB <= 0 {
		t.Fatalf("missing CPU, memory or disk capacity: %+v", res)
	}
	if res.UsedMemoryMB < 0 || res.UsedMemoryMB > res.TotalMemoryMB || res.UsedDiskMB < 0 || res.UsedDiskMB > res.TotalDiskMB {
		t.Fatalf("invalid usage: %+v", res)
	}
}

func TestWindowsCPUUsageNeedsTwoValidSamples(t *testing.T) {
	var sampler cpuSampler
	now := time.Now()
	if sampler.sample(now, 100, 200) != nil {
		t.Error("first read is only a baseline")
	}
	usage := sampler.sample(now.Add(time.Second), 175, 300)
	if usage == nil || *usage != 25 {
		t.Errorf("expected 25 percent CPU usage, got %v", usage)
	}
	if sampler.sample(now.Add(2*time.Second), 175, 300) != nil {
		t.Error("reported usage with no elapsed CPU time")
	}
	if sampler.sample(now.Add(3*time.Second), 5, 10) != nil {
		t.Error("reported usage across a counter reset")
	}
}
