package config

import "testing"

func TestSendModeAndAutoUpdateLock(t *testing.T) {
	t.Setenv("QUIETLOGS_API_KEY", "ql_live_x")
	for _, c := range []struct {
		send, auto        string
		metadata, lockOff bool
		err               bool
	}{
		{"", "", false, false, false},
		{"errors", "true", false, false, false},
		{"metadata", "false", true, true, false},
		{"METADATA", "off", true, true, false},
		{"nothing", "", false, false, true},
	} {
		t.Setenv("QUIETLOGS_SEND", c.send)
		t.Setenv("QUIETLOGS_AUTO_UPDATE", c.auto)
		cfg, err := Load()
		if (err != nil) != c.err {
			t.Fatalf("send=%q: err %v", c.send, err)
		}
		if err == nil && (cfg.MetadataOnly != c.metadata || cfg.AutoUpdateOff != c.lockOff) {
			t.Errorf("send=%q auto=%q: got metadata=%v lockOff=%v", c.send, c.auto, cfg.MetadataOnly, cfg.AutoUpdateOff)
		}
	}
}
