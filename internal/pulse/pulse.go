// Package pulse читает «Пульс» МИРЭА (pulse.mirea.ru): пары дня, открыта ли отметка группы и сколько человек отмечено.
//
// Открытого API у Пульса нет, бот вызывает те же методы, что и сам сайт, и только на чтение: методов, которые
// что-то отмечают или меняют, здесь нет и быть не должно. Входит бот через ту же сессию SSO, что и в СДО.
package pulse

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
)

// DefaultURL — адрес Пульса.
const DefaultURL = "https://pulse.mirea.ru"

var (
	// ErrLogin — SSO не пустила в Пульс без пароля: нужна новая cookie SSO.
	ErrLogin = errors.New("Пульс просит войти заново")
	// ErrBlocked — защита сайта не пускает адрес, с которого работает бот.
	ErrBlocked = errors.New("Пульс не пускает сервер бота (защита DDoS-Guard)")
	// ErrDenied — у этого входа нет прав на такие данные.
	ErrDenied = errors.New("Пульс не показывает это студенту")

	errAuth = errors.New("сессия Пульса закончилась")
)

const (
	maxAnswer = 4 << 20
	userAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"

	lessonAPI = "rtu_tc.attendance.api.LessonService/"
	markAPI   = "rtu_tc.attendance.api.AttendanceService/"
	logAPI    = "rtu_tc.attendance.api.VisitingLogService/"
)

// Роли в журнале группы.
const (
	RoleStudent = 1
	RoleHead    = 2
	RoleDeputy  = 3
)

type Client struct {
	base *url.URL
	sso  string // host SSO: кроме него и самого Пульса, никуда не ходим
	http *http.Client

	// Around оборачивает вход: бот следит, чтобы не входить одновременно с СДО, и сохраняет обновлённую cookie SSO.
	Around func(login func() error) error
}

// New создаёт клиента. browser хранит cookie SSO, по которой Пульс пускает без пароля; ssoURL — её адрес.
func New(base, ssoURL string, browser *http.Client) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
		return nil, fmt.Errorf("адрес Пульса должен быть вида %s, получено %q", DefaultURL, base)
	}
	s, err := url.Parse(ssoURL)
	if err != nil || s.Host == "" {
		return nil, fmt.Errorf("непонятный адрес SSO %q", ssoURL)
	}
	c := &Client{base: u, sso: s.Host}
	h := *browser
	h.Timeout = 30 * time.Second
	h.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("слишком много перенаправлений")
		}
		if r.URL.Host != u.Host && r.URL.Host != s.Host || r.URL.Scheme != u.Scheme {
			return fmt.Errorf("Пульс отправляет на чужой адрес %s", r.URL.Host)
		}
		return nil
	}
	c.http = &h
	return c, nil
}

// URL — страница Пульса для кнопки.
func (c *Client) URL(path string) string { return c.base.String() + path }

func (c *Client) do(req *http.Request) (*http.Response, []byte, error) {
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept-Language", "ru-RU,ru;q=0.9")
	resp, err := c.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) { // в адресе бывает код входа, в журнал ему нельзя
			err = ue.Err
		}
		return nil, nil, fmt.Errorf("Пульс не отвечает: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil {
		return nil, nil, fmt.Errorf("Пульс не отвечает: %w", err)
	}
	if len(body) > maxAnswer {
		return nil, nil, errors.New("Пульс прислал слишком большой ответ")
	}
	if resp.StatusCode == http.StatusForbidden && strings.Contains(strings.ToLower(resp.Header.Get("Server")), "ddos-guard") &&
		!strings.HasPrefix(resp.Header.Get("Content-Type"), "application/grpc") {
		return nil, nil, ErrBlocked
	}
	return resp, body, nil
}

// login входит в Пульс через живую сессию SSO: SSO отдаёт форму с одноразовым кодом, бот отправляет её Пульсу.
func (c *Client) login(ctx context.Context) error {
	q := url.Values{"redirectUri": {c.URL("/")}, "rememberMe": {"True"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL("/api/auth/login?")+q.Encode(), nil)
	if err != nil {
		return err
	}
	resp, body, err := c.do(req)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 500 {
		return fmt.Errorf("вход в Пульс: HTTP %d", resp.StatusCode)
	}
	if resp.Request.URL.Host == c.base.Host {
		return nil // SSO обошлась без формы
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return err
	}
	form := doc.Find("form").FilterFunction(func(_ int, f *goquery.Selection) bool {
		return f.Find(`input[name="code"]`).Length() > 0 && f.Find(`input[name="password"]`).Length() == 0
	}).First()
	if form.Length() == 0 {
		return ErrLogin
	}
	action, err := resp.Request.URL.Parse(form.AttrOr("action", ""))
	if err != nil {
		return err
	}
	// Код отдаём только Пульсу и никуда больше.
	if action.Host != c.base.Host || action.Scheme != c.base.Scheme {
		return fmt.Errorf("SSO предлагает отправить код на чужой адрес %s", action.Host)
	}
	values := url.Values{}
	form.Find("input[name]").Each(func(_ int, in *goquery.Selection) {
		values.Add(in.AttrOr("name", ""), in.AttrOr("value", ""))
	})
	req, err = http.NewRequestWithContext(ctx, http.MethodPost, action.String(), strings.NewReader(values.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, _, err = c.do(req)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("Пульс не принял вход: HTTP %d", resp.StatusCode)
	}
	return nil
}

// call вызывает метод; если сессия Пульса закончилась, один раз входит заново.
func (c *Client) call(ctx context.Context, method string, args []byte) (message, error) {
	m, err := c.once(ctx, method, args)
	if !errors.Is(err, errAuth) {
		return m, err
	}
	enter := func() error { return c.login(ctx) }
	if c.Around != nil {
		err = c.Around(enter)
	} else {
		err = enter()
	}
	if err != nil {
		return nil, err
	}
	if m, err = c.once(ctx, method, args); errors.Is(err, errAuth) {
		return nil, ErrLogin
	}
	return m, err
}

func (c *Client) once(ctx context.Context, method string, args []byte) (message, error) {
	frame := binary.BigEndian.AppendUint32([]byte{0}, uint32(len(args)))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL("/"+method), bytes.NewReader(append(frame, args...)))
	if err != nil {
		return nil, err
	}
	for k, v := range map[string]string{"Content-Type": "application/grpc-web+proto", "X-Grpc-Web": "1",
		"X-Requested-With": "XMLHttpRequest", "Pulse-App-Type": "pulse-app"} {
		req.Header.Set(k, v)
	}
	resp, body, err := c.do(req)
	if err != nil {
		return nil, err
	}
	_, name, _ := strings.Cut(method, "/")
	if resp.StatusCode == http.StatusUnauthorized || resp.Request.URL.Host != c.base.Host {
		return nil, errAuth
	}
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/grpc") {
		return nil, fmt.Errorf("Пульс %s: непонятный ответ (HTTP %d)", name, resp.StatusCode)
	}
	data, status, text, err := unframe(body)
	if err != nil {
		return nil, err
	}
	if status == "" {
		status, text = resp.Header.Get("Grpc-Status"), resp.Header.Get("Grpc-Message")
	}
	switch status {
	case "", "0":
		return parse(data)
	case "16":
		return nil, errAuth
	case "7":
		return nil, ErrDenied
	}
	if t, err := url.PathUnescape(text); err == nil {
		text = t
	}
	if r := []rune(text); len(r) > 200 {
		text = string(r[:200]) + "…"
	}
	return nil, fmt.Errorf("Пульс %s: %s (код %s)", name, text, status)
}

// unframe делит ответ gRPC-Web на данные и итог.
func unframe(body []byte) (data []byte, status, text string, err error) {
	for len(body) > 0 {
		if len(body) < 5 {
			return nil, "", "", errProto
		}
		flag, size := body[0], uint64(binary.BigEndian.Uint32(body[1:5]))
		if body = body[5:]; size > uint64(len(body)) || flag&1 != 0 {
			return nil, "", "", errProto
		}
		chunk := body[:size]
		body = body[size:]
		if flag&0x80 == 0 {
			data = append(data, chunk...)
			continue
		}
		for line := range strings.SplitSeq(string(chunk), "\n") {
			k, v, _ := strings.Cut(line, ":")
			switch strings.ToLower(strings.TrimSpace(k)) {
			case "grpc-status":
				status = strings.TrimSpace(v)
			case "grpc-message":
				text = strings.TrimSpace(v)
			}
		}
	}
	return data, status, text, nil
}

// ---------- что читаем ----------

// Lesson — пара в журнале того, чьим входом пользуется бот.
type Lesson struct {
	ID         string
	Start, End time.Time
	Subject    string
	Type       string // ЛК, ПР, ЛАБ…
	Rooms      []string
	SubGroups  []int
	Open       bool      // преподаватель открыл ответственному отметку группы
	OpenUntil  time.Time // до какого времени; может быть неизвестно
}

// CanMark — ответственный сейчас может отметить группу.
func (l Lesson) CanMark(now time.Time) bool {
	return l.Open && (l.OpenUntil.IsZero() || l.OpenUntil.After(now))
}

// Lessons — пары одного дня. Черновики и пары, убранные из расписания, пропускаем.
func (c *Client) Lessons(ctx context.Context, day time.Time) ([]Lesson, error) {
	date := putInt(putInt(putInt(nil, 1, uint64(day.Year())), 2, uint64(day.Month())), 3, uint64(day.Day()))
	m, err := c.call(ctx, lessonAPI+"GetAvailableLessonsOfVisitingLogs", putBytes(nil, 2, date))
	if err != nil {
		return nil, err
	}
	var list []Lesson
	for _, x := range m.all(2) {
		x = x.at(3)
		l := Lesson{ID: x.str(1), Start: x.time(2), End: x.time(3), Subject: x.at(4).str(2), Type: x.at(5).str(2),
			SubGroups: x.ints(11), Open: x.at(8).int(2) != 0, OpenUntil: x.at(8).time(1)}
		if l.ID == "" || l.Start.IsZero() || l.End.Before(l.Start) || x.int(9) != 0 || x.int(12) != 0 {
			continue
		}
		for _, r := range x.all(6) {
			room := r.str(2)
			if b := r.str(3); b != "" && room != "" && !strings.Contains(room, b) {
				room += " (" + b + ")"
			}
			if room != "" {
				l.Rooms = append(l.Rooms, room)
			}
		}
		list = append(list, l)
	}
	return list, nil
}

// Mark — отметка одного студента. Чья она, бот не читает.
type Mark struct {
	Present bool
}

func readMark(m message) Mark { return Mark{m.at(7).has(2)} }

// Info — журнал пары глазами того, чьим входом пользуется бот.
type Info struct {
	LogID, Group string
	Role         int
	Public       bool // отметки группы открыты всем студентам
	Mark         Mark // его собственная отметка
}

// SeesGroup — Пульс показывает ему отметки всей группы.
func (i Info) SeesGroup() bool { return i.LogID != "" && (i.Role == RoleHead || i.Public) }

func (c *Client) Info(ctx context.Context, lessonID string) (Info, error) {
	m, err := c.call(ctx, markAPI+"GetAttendanceInLessonForStudent", putBytes(nil, 1, lessonID))
	if err != nil {
		return Info{}, err
	}
	who, log := m.at(1, 1), m.at(1, 1, 2)
	return Info{LogID: log.str(1), Group: log.str(2), Role: int(who.int(4)), Public: m.at(4).int(15) != 0, Mark: readMark(m.at(1, 2))}, nil
}

// Marks — отметки всей группы на паре.
func (c *Client) Marks(ctx context.Context, lessonID, logID string) ([]Mark, error) {
	m, err := c.call(ctx, markAPI+"GetAttendanceForLesson", putBytes(putBytes(nil, 1, lessonID), 2, logID))
	if err != nil {
		return nil, err
	}
	var list []Mark
	for _, s := range m.all(1) {
		list = append(list, readMark(s.at(7)))
	}
	return list, nil
}

// Me — группа и роль в действующем журнале.
func (c *Client) Me(ctx context.Context) (group string, role int, err error) {
	m, err := c.call(ctx, logAPI+"GetAvailableVisitingLogsOfStudent", nil)
	if err != nil {
		return "", 0, err
	}
	for _, x := range m.all(2) {
		if log := x.at(2); log.int(3) == 0 {
			group, role = log.str(2), int(x.int(4))
		}
	}
	return group, role, nil
}
