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

func TestWebAppURL(t *testing.T) {
	t.Setenv("TELEGRAM_TOKEN", "x")
	for v, ok := range map[string]bool{"": true, "https://bot.example.ts.net": true, "http://bot.example": false, "bot.example": false} {
		t.Setenv("WEBAPP_URL", v)
		if c, err := Load("нет-такого-файла"); (err == nil) != ok || ok && c.WebAppURL != v {
			t.Errorf("WEBAPP_URL=%q: %v", v, err)
		}
	}
}

func TestAISettings(t *testing.T) {
	t.Setenv("TELEGRAM_TOKEN", "x")
	for _, c := range []struct {
		url, model string
		ok         bool
	}{
		{"", "", true}, {"https://api.example/v1", "m", true}, {"http://localhost:11434/v1", "m", true}, {"http://192.168.1.5:11434/v1", "m", true},
		{"http://api.example/v1", "m", false}, {"http://8.8.8.8/v1", "m", false}, {"api.example/v1", "m", false},
		{"https://api.example/v1", "", false}, {"", "m", false},
	} {
		t.Setenv("AI_URL", c.url)
		t.Setenv("AI_MODEL", c.model)
		if cfg, err := Load("нет-такого-файла"); (err == nil) != c.ok || c.ok && cfg.AIDailyLimit != 100 {
			t.Errorf("%q %q: %v", c.url, c.model, err)
		}
	}
}
