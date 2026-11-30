package selfstats

import (
	"runtime"
	"testing"
)

func TestParseRSS(t *testing.T) {
	got, err := ParseRSS("Name:\tquietlogs\nVmPeak:\t 9000 kB\nVmRSS:\t    6144 kB\nThreads: 7\n")
	if err != nil || got != 6144*1024 {
		t.Fatalf("got %d, %v", got, err)
	}
	for _, bad := range []string{"", "VmRSS:\n", "VmRSS: x kB", "VmRSS: -5 kB", "Name: a"} {
		if _, err := ParseRSS(bad); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestParseCPUSeconds(t *testing.T) {
	// comm contains spaces and a ')' to make sure we split after the LAST ')'.
	stat := "1 (quiet logs) x) S 0 1 1 0 -1 4194560 100 0 0 0 250 50 0 0 20 0 7 0 1 2 3"
	got, err := ParseCPUSeconds(stat)
	if err != nil || got != 3.0 {
		t.Fatalf("got %v, %v (want 3.0 = (250+50)/100)", got, err)
	}
	for _, bad := range []string{"", "1 (a) S 0 1", "1 (a) S 0 1 1 0 -1 4 1 0 0 0 x 50 0"} {
		if _, err := ParseCPUSeconds(bad); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestReadOnLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs /proc")
	}
	s, err := Read()
	if err != nil {
		t.Fatal(err)
	}
	if s.RSSBytes <= 0 || s.CPUSeconds < 0 || s.Goroutines < 1 {
		t.Fatalf("implausible stats %+v", s)
	}
}
