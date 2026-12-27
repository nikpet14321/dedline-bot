// Package config читает настройки бота из переменных окружения и файла .env.
package config

import (
	"bufio"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // встроенная база часовых поясов, чтобы Europe/Moscow работал везде
)

type Config struct {
	TelegramToken string
	GroupChatID   int64   // общий чат группы (дедлайны, напоминания)
	AdminID       int64   // твой Telegram ID (изменения, ошибки, команды управления)
	Editors       []int64 // староста и зам: общие дедлайны и файлы с домашкой, как и владелец

	SDOURL        string // https://online-edu.mirea.ru
	MoodleSession string // начальное значение cookie MoodleSession (можно прислать позже командой /cookie)

	SSOURL string // realm SSO МИРЭА для автоперезахода: https://sso.mirea.ru/realms/mirea

	PulseURL string // https://pulse.mirea.ru; пусто — Пульс выключен

	ScheduleURL   string // https://schedule-of.mirea.ru
	ScheduleGroup string // например ИКБО-10-24

	StateFile string

	DeadlineInterval time.Duration
	CoursesInterval  time.Duration
	ScheduleInterval time.Duration
	SSOInterval      time.Duration // как часто проверять сессию SSO
	GradesInterval   time.Duration // как часто проверять оценки
	MonthsAhead      int           // на сколько месяцев вперёд смотреть календарь СДО
	Jitter           float64       // случайный разброс интервалов: 0.3 = ±30%

	// Тихие часы для чата группы (минуты от полуночи). QuietFrom == QuietTo — выключены.
	QuietFrom, QuietTo int

	// Telegram Mini App. WebAppURL пустой — приложение выключено.
	WebAppURL    string // публичный https-адрес, по которому Telegram открывает приложение
	WebAppListen string // где слушать на этой машине (наружу выводит туннель или прокси)
	WebAppLink   string // прямая ссылка t.me/бот/приложение для кнопки в группе (необязательно)

	// ИИ для поддержки: любой сервис с API в формате OpenAI. AIURL пустой — на вопросы отвечает только владелец.
	AIURL, AIKey, AIModel string
	AIDailyLimit          int // сколько ответов ИИ в сутки на всех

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
		PulseURL:      strings.TrimRight(get("PULSE_URL", "https://pulse.mirea.ru"), "/"),
		ScheduleURL:   strings.TrimRight(get("SCHEDULE_URL", "https://schedule-of.mirea.ru"), "/"),
		ScheduleGroup: strings.TrimSpace(os.Getenv("SCHEDULE_GROUP")),
		StateFile:     get("STATE_FILE", "state.json"),
		WebAppURL:     get("WEBAPP_URL", ""),
		WebAppListen:  get("WEBAPP_LISTEN", "127.0.0.1:8080"),
		WebAppLink:    get("WEBAPP_LINK", ""),
		AIURL:         get("AI_URL", ""),
		AIKey:         get("AI_KEY", ""),
		AIModel:       get("AI_MODEL", ""),
	}
	if c.TelegramToken == "" {
		return nil, fmt.Errorf("не задан TELEGRAM_TOKEN")
	}

	if c.PulseURL == "off" {
		c.PulseURL = ""
	} else if u, err := url.Parse(c.PulseURL); err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("PULSE_URL: нужен адрес вида https://… или off, получено %q", c.PulseURL)
	}

	for key, v := range map[string]string{"WEBAPP_URL": c.WebAppURL, "WEBAPP_LINK": c.WebAppLink} {
		if u, err := url.Parse(v); v != "" && (err != nil || u.Scheme != "https" || u.Host == "") {
			return nil, fmt.Errorf("%s: нужен адрес вида https://…, получено %q", key, v)
		}
	}

	if err := checkAIURL(c.AIURL); err != nil {
		return nil, fmt.Errorf("AI_URL: %w", err)
	}
	if (c.AIURL == "") != (c.AIModel == "") {
		return nil, fmt.Errorf("AI_URL и AI_MODEL нужно задать вместе (или убрать оба, тогда на вопросы отвечаешь только ты)")
	}

	var err error
	limit, err := getInt("AI_DAILY_LIMIT", 100)
	if err != nil {
		return nil, err
	}
	c.AIDailyLimit = int(limit)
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
	if c.GradesInterval, err = getDur("GRADES_INTERVAL", time.Hour); err != nil {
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
	for _, part := range strings.FieldsFunc(os.Getenv("EDITORS"), func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("EDITORS: ожидаются Telegram ID через запятую, непонятно %q", part)
		}
		c.Editors = append(c.Editors, id)
	}
	if c.QuietFrom, c.QuietTo, err = ParseQuietHours(get("QUIET_HOURS", "23-8")); err != nil {
		return nil, fmt.Errorf("QUIET_HOURS: %w", err)
	}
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

// checkAIURL требует https: иначе ключ и вопросы пойдут по сети открытым текстом.
// Без шифрования можно только к модели на этой же машине или в домашней сети.
func checkAIURL(v string) error {
	if v == "" {
		return nil
	}
	u, err := url.Parse(v)
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
		return fmt.Errorf("нужен адрес вида https://…/v1, получено %q", v)
	}
	if u.Scheme == "http" && u.Hostname() != "localhost" {
		if ip := net.ParseIP(u.Hostname()); ip == nil || !ip.IsLoopback() && !ip.IsPrivate() {
			return fmt.Errorf("http без шифрования можно только для localhost и домашней сети, для остальных — https")
		}
	}
	return nil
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

// ParseQuietHours разбирает «23-8», «23:30-07:45» или «off» в минуты от полуночи.
func ParseQuietHours(v string) (from, to int, err error) {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "off" || v == "0" || v == "нет" {
		return 0, 0, nil
	}
	a, b, ok := strings.Cut(v, "-")
	if !ok {
		return 0, 0, fmt.Errorf("ожидается вида 23-8 или 23:00-08:00 (или off), получено %q", v)
	}
	if from, err = parseClock(a); err != nil {
		return 0, 0, err
	}
	if to, err = parseClock(b); err != nil {
		return 0, 0, err
	}
	return from, to, nil
}

func parseClock(s string) (int, error) {
	s = strings.TrimSpace(s)
	h, m, _ := strings.Cut(s, ":")
	hh, err1 := strconv.Atoi(h)
	mm := 0
	var err2 error
	if m != "" {
		mm, err2 = strconv.Atoi(m)
	}
	if err1 != nil || err2 != nil || hh < 0 || hh > 24 || mm < 0 || mm > 59 || (hh == 24 && mm > 0) {
		return 0, fmt.Errorf("непонятное время %q", s)
	}
	return (hh*60 + mm) % (24 * 60), nil
}
