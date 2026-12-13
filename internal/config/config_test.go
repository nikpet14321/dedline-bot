package config

import "testing"

func TestJitterSetting(t *testing.T) {
	cases := []struct {
		val     string
		want    float64
		wantErr bool
	}{
		{"", 0.3, false},
		{"0", 0, false},
		{"15%", 0.15, false},
		{"95", 0, true},
		{"abc", 0, true},
	}
	for _, c := range cases {
		t.Setenv("TELEGRAM_TOKEN", "x")
		t.Setenv("JITTER", c.val)
		cfg, err := Load("testdata-no-such.env")
		if c.wantErr {
			if err == nil {
				t.Errorf("JITTER=%q: ожидалась ошибка", c.val)
			}
			continue
		}
		if err != nil {
			t.Fatalf("JITTER=%q: %v", c.val, err)
		}
		if cfg.Jitter != c.want {
			t.Errorf("JITTER=%q: получили %v, ждали %v", c.val, cfg.Jitter, c.want)
		}
	}
}
