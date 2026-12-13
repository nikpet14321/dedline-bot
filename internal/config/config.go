// Package config читает настройки бота из переменных окружения и файла .env.
package config

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // встроенная база часовых поясов, чтобы Europe/Moscow работал везде
)

type Config struct {
	TelegramToken string
	GroupChatID   int64 // общий чат группы (дедлайны, напоминания)
	AdminID       int64 // твой Telegram ID (изменения, ошибки, команды управления)

	SDOURL        string // https://online-edu.mirea.ru
	MoodleSession string // начальное значение cookie MoodleSession (можно прислать позже командой /cookie)

	SSOURL string // realm SSO МИРЭА для автоперезахода: https://sso.mirea.ru/realms/mirea

	ScheduleURL   string // https://schedule-of.mirea.ru
	ScheduleGroup string // например ИКБО-10-24

	StateFile string

	DeadlineInterval time.Duration
	CoursesInterval  time.Duration
	ScheduleInterval time.Duration
	SSOInterval      time.Duration // как часто проверять сессию SSO
	MonthsAhead      int           // на сколько месяцев вперёд смотреть календарь СДО
	Jitter           float64       // случайный разброс интервалов: 0.3 = ±30%

	Location *time.Location
}

// Load загружает .env (если он есть) и собирает конфиг.
func Load(envFile string) (*Config, error) {
	if err := loadDotEnv(envFile); err != nil {
		return nil, err
	}

	c := &Config{
		TelegramToken: os.Getenv("TELEGRAM_TOKEN"),
		SDOURL:        strings.TrimRight(get("SDO_URL", "https://online-edu.mirea.ru"), "/"),
		MoodleSession: os.Getenv("MOODLE_SESSION"),
		SSOURL:        strings.TrimRight(get("SSO_URL", "https://sso.mirea.ru/realms/mirea"), "/"),
		ScheduleURL:   strings.TrimRight(get("SCHEDULE_URL", "https://schedule-of.mirea.ru"), "/"),
		ScheduleGroup: strings.TrimSpace(os.Getenv("SCHEDULE_GROUP")),
		StateFile:     get("STATE_FILE", "state.json"),
	}
	if c.TelegramToken == "" {
		return nil, fmt.Errorf("не задан TELEGRAM_TOKEN")
	}

	var err error
	if c.GroupChatID, err = getInt("GROUP_CHAT_ID", 0); err != nil {
		return nil, err
	}
	if c.AdminID, err = getInt("ADMIN_ID", 0); err != nil {
		return nil, err
	}
	if c.DeadlineInterval, err = getDur("DEADLINE_INTERVAL", 10*time.Minute); err != nil {
		return nil, err
	}
	if c.CoursesInterval, err = getDur("COURSES_INTERVAL", 30*time.Minute); err != nil {
		return nil, err
	}
	if c.ScheduleInterval, err = getDur("SCHEDULE_INTERVAL", time.Hour); err != nil {
		return nil, err
	}
	if c.SSOInterval, err = getDur("SSO_INTERVAL", 30*time.Minute); err != nil {
		return nil, err
	}
	jitter, err := getInt("JITTER", 30, "%")
	if err != nil {
		return nil, err
	}
	if jitter < 0 || jitter > 90 {
		return nil, fmt.Errorf("JITTER: разброс должен быть от 0 до 90 (процентов), получено %d", jitter)
	}
	c.Jitter = float64(jitter) / 100
	months, err := getInt("MONTHS_AHEAD", 3)
	if err != nil {
		return nil, err
	}
	c.MonthsAhead = int(months)
	if c.MonthsAhead < 1 {
		c.MonthsAhead = 1
	}

	if c.Location, err = time.LoadLocation(get("TIMEZONE", "Europe/Moscow")); err != nil {
		return nil, fmt.Errorf("TIMEZONE: %w", err)
	}
	return c, nil
}

func get(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// getInt читает целое число; suffix (например "%") можно писать после числа.
func getInt(key string, def int64, suffix ...string) (int64, error) {
	v := strings.TrimSpace(os.Getenv(key))
	for _, sfx := range suffix {
		v = strings.TrimSpace(strings.TrimSuffix(v, sfx))
	}
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: ожидается число, получено %q", key, v)
	}
	return n, nil
}

func getDur(key string, def time.Duration) (time.Duration, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s: ожидается длительность вида 10m или 1h, получено %q", key, v)
	}
	if d < time.Minute {
		return 0, fmt.Errorf("%s: слишком маленький интервал (минимум 1m)", key)
	}
	return d, nil
}

// loadDotEnv читает файл KEY=VALUE. Уже заданные переменные окружения не перезаписываются.
func loadDotEnv(path string) error {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		if _, exists := os.LookupEnv(k); !exists {
			os.Setenv(k, v)
		}
	}
	return sc.Err()
}
