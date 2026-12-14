// Package sdo работает с СДО МИРЭА (Moodle 4.5, online-edu.mirea.ru) по cookie сессии.
//
// Вход в СДО идёт через sso.mirea.ru с 2FA, а мобильный API Moodle выключен,
// поэтому бот использует cookie MoodleSession из браузера и внутренний AJAX-API
// Moodle (тот же, которым пользуется сама страница СДО), а курсы читает из HTML.
package sdo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"

	"dedline-bot/internal/storage"
)

const cookieName = "MoodleSession"

// ErrSessionExpired — сессия СДО недействительна, нужна новая cookie.
var ErrSessionExpired = errors.New("сессия СДО истекла или недействительна")

type Client struct {
	mu      sync.Mutex
	base    *url.URL
	http    *http.Client
	jar     *cookiejar.Jar
	sesskey string
	userID  int64           // id пользователя в СДО (из M.cfg на странице)
	ssoBase *url.URL        // realm SSO (Keycloak), через который СДО пускает пользователя
	retry   []time.Duration // паузы перед повторами при сетевых сбоях
}

func New(base string) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	jar, _ := cookiejar.New(nil)
	// СДО иногда отвечает очень медленно (особенно рядом с техработами),
	// поэтому таймауты больше стандартных.
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSHandshakeTimeout = 30 * time.Second
	tr.ResponseHeaderTimeout = 60 * time.Second
	c := &Client{
		base:  u,
		jar:   jar,
		http:  &http.Client{Timeout: 90 * time.Second, Jar: jar, Transport: tr},
		retry: []time.Duration{5 * time.Second, 20 * time.Second},
	}
	if err := c.SetSSOURL(DefaultSSOURL); err != nil {
		return nil, err
	}
	return c, nil
}

// SetSession задаёт значение cookie MoodleSession.
func (c *Client) SetSession(value string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, cookieName+"=")
	c.jar.SetCookies(c.base, []*http.Cookie{{Name: cookieName, Value: value, Path: "/"}})
	c.sesskey = ""
}

// Session возвращает текущее значение cookie (Moodle может его обновить).
func (c *Client) Session() string {
	for _, ck := range c.jar.Cookies(c.base) {
		if ck.Name == cookieName {
			return ck.Value
		}
	}
	return ""
}

func (c *Client) abs(path string) string {
	return c.base.String() + path
}

// do выполняет запрос. При сетевых сбоях и ответах 502/503/504 повторяет его
// (паузы из c.retry), а в тексте ошибки не показывает адрес с sesskey.
func (c *Client) do(req *http.Request) (*http.Response, []byte, error) {
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36")
	req.Header.Set("Accept-Language", "ru-RU,ru;q=0.9")
	ctx := req.Context()

	var lastErr error
	for attempt := 0; ; attempt++ {
		r := req
		if attempt > 0 {
			r = req.Clone(ctx)
			if req.GetBody != nil {
				body, err := req.GetBody()
				if err != nil {
					return nil, nil, err
				}
				r.Body = body
			}
		}
		resp, body, err := c.once(r)
		retryable := err != nil || resp.StatusCode == http.StatusBadGateway ||
			resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout
		if !retryable || attempt >= len(c.retry) || ctx.Err() != nil {
			if err != nil {
				return nil, nil, cleanErr(req, err)
			}
			return resp, body, nil
		}
		if err != nil {
			lastErr = err
		} else {
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		select {
		case <-ctx.Done():
			return nil, nil, cleanErr(req, lastErr)
		case <-time.After(c.retry[attempt]):
		}
	}
}

func (c *Client) once(req *http.Request) (*http.Response, []byte, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 30<<20))
	return resp, body, err
}

// cleanErr превращает «Post "https://...?sesskey=...": ошибка» в «СДО не отвечает (/lib/ajax/service.php): ошибка»:
// в тексте нет ни sesskey, ни кодов SSO.
func cleanErr(req *http.Request, err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	site := "СДО"
	if strings.HasPrefix(req.URL.Path, "/realms/") {
		site = "SSO"
	}
	return fmt.Errorf("%s не отвечает (%s): %w", site, req.URL.Path, err)
}

func isLoginPage(resp *http.Response) bool {
	p := resp.Request.URL.Path
	return strings.Contains(p, "/login/") || strings.Contains(resp.Request.URL.Host, "sso.")
}

var (
	sesskeyRe = regexp.MustCompile(`"sesskey":"([^"]+)"`)
	userIDRe  = regexp.MustCompile(`"userId":(\d+)`)
)

// getPage загружает страницу СДО и проверяет, что мы залогинены.
func (c *Client) getPage(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.abs(path), nil)
	if err != nil {
		return nil, err
	}
	resp, body, err := c.do(req)
	if err != nil {
		return nil, err
	}
	if isLoginPage(resp) || bytes.Contains(body, []byte(`class="notloggedin`)) || bytes.Contains(body, []byte(` notloggedin `)) {
		return nil, ErrSessionExpired
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("СДО: %s вернул HTTP %d", path, resp.StatusCode)
	}
	if m := sesskeyRe.FindSubmatch(body); m != nil {
		c.mu.Lock()
		c.sesskey = string(m[1])
		if u := userIDRe.FindSubmatch(body); u != nil {
			fmt.Sscan(string(u[1]), &c.userID)
		}
		c.mu.Unlock()
	}
	return body, nil
}

// Check проверяет, жива ли сессия (заодно получает sesskey).
func (c *Client) Check(ctx context.Context) error {
	if c.Session() == "" {
		return ErrSessionExpired
	}
	body, err := c.getPage(ctx, "/my/")
	if err != nil {
		return err
	}
	if !sesskeyRe.Match(body) {
		return ErrSessionExpired
	}
	return nil
}

type ajaxResp struct {
	Error     bool            `json:"error"`
	Data      json.RawMessage `json:"data"`
	Exception *struct {
		Message   string `json:"message"`
		ErrorCode string `json:"errorcode"`
	} `json:"exception"`
}

var sessionErrors = map[string]bool{
	"invalidsesskey":       true,
	"servicerequireslogin": true,
	"requireloginerror":    true,
	"sitepolicynotagreed":  true,
}

// call вызывает метод AJAX-API Moodle.
func (c *Client) call(ctx context.Context, method string, args any, out any) error {
	for attempt := 0; attempt < 2; attempt++ {
		c.mu.Lock()
		key := c.sesskey
		c.mu.Unlock()
		if key == "" {
			if err := c.Check(ctx); err != nil {
				return err
			}
			c.mu.Lock()
			key = c.sesskey
			c.mu.Unlock()
		}

		payload, _ := json.Marshal([]map[string]any{{"index": 0, "methodname": method, "args": args}})
		u := c.abs("/lib/ajax/service.php?sesskey=" + url.QueryEscape(key) + "&info=" + url.QueryEscape(method))
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		resp, body, err := c.do(req)
		if err != nil {
			return err
		}
		if isLoginPage(resp) {
			return ErrSessionExpired
		}

		var res []ajaxResp
		var single ajaxResp
		if err := json.Unmarshal(body, &res); err != nil || len(res) == 0 {
			// при ошибке сессии Moodle иногда отвечает одним объектом, а не массивом
			if json.Unmarshal(body, &single) != nil {
				return fmt.Errorf("СДО %s: непонятный ответ (HTTP %d)", method, resp.StatusCode)
			}
			res = []ajaxResp{single}
		}
		r := res[0]
		if r.Error || r.Exception != nil {
			code, msg := "", ""
			if r.Exception != nil {
				code, msg = r.Exception.ErrorCode, r.Exception.Message
			}
			if sessionErrors[code] {
				c.mu.Lock()
				c.sesskey = ""
				c.mu.Unlock()
				if attempt == 0 {
					continue // попробуем ещё раз со свежим sesskey
				}
				return ErrSessionExpired
			}
			return fmt.Errorf("СДО %s: %s (%s)", method, msg, code)
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(r.Data, out)
	}
	return ErrSessionExpired
}

// ---------- календарь ----------

type Event struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	ActivityName string `json:"activityname"`
	EventType    string `json:"eventtype"`
	ModuleName   string `json:"modulename"`
	TimeStart    int64  `json:"timestart"`
	URL          string `json:"url"`
	Course       *struct {
		ID       int64  `json:"id"`
		FullName string `json:"fullname"`
	} `json:"course"`
}

type monthlyView struct {
	Weeks []struct {
		Days []struct {
			Events []Event `json:"events"`
		} `json:"days"`
	} `json:"weeks"`
}

// MonthEvents возвращает все события календаря за месяц (включая уже сданные задания).
func (c *Client) MonthEvents(ctx context.Context, year int, month time.Month) ([]Event, error) {
	var mv monthlyView
	err := c.call(ctx, "core_calendar_get_calendar_monthly_view", map[string]any{
		"year": year, "month": int(month), "courseid": 1, "categoryid": 0,
		"includenavigation": false, "mini": true, "day": 1,
	}, &mv)
	if err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	var out []Event
	for _, w := range mv.Weeks {
		for _, d := range w.Days {
			for _, e := range d.Events {
				if !seen[e.ID] {
					seen[e.ID] = true
					out = append(out, e)
				}
			}
		}
	}
	return out, nil
}

// IsDeadline — событие является сроком сдачи задания или закрытием теста.
func IsDeadline(e Event) bool {
	switch e.EventType {
	case "due", "close", "cutoff":
		return true
	}
	return false
}

// ---------- курсы ----------

type Course struct {
	ID       int64  `json:"id"`
	FullName string `json:"fullname"`
	ViewURL  string `json:"viewurl"`
}

// Courses — текущие курсы студента.
func (c *Client) Courses(ctx context.Context) ([]Course, error) {
	var r struct {
		Courses []Course `json:"courses"`
	}
	err := c.call(ctx, "core_course_get_enrolled_courses_by_timeline_classification", map[string]any{
		"classification": "inprogress", "limit": 0, "offset": 0, "sort": "fullname",
	}, &r)
	return r.Courses, err
}

// CourseActivities разбирает страницу курса и возвращает его элементы.
func (c *Client) CourseActivities(ctx context.Context, courseID int64) (map[string]storage.Activity, error) {
	body, err := c.getPage(ctx, fmt.Sprintf("/course/view.php?id=%d", courseID))
	if err != nil {
		return nil, err
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	acts := map[string]storage.Activity{}
	doc.Find("li.activity").Each(func(_ int, s *goquery.Selection) {
		id, ok := s.Attr("data-id")
		if !ok {
			id = strings.TrimPrefix(s.AttrOr("id", ""), "module-")
		}
		if id == "" {
			return
		}
		name := s.Find("[data-activityname]").First().AttrOr("data-activityname", "")
		if name == "" {
			inst := s.Find(".instancename").First().Clone()
			inst.Find(".accesshide").Remove()
			name = strings.TrimSpace(inst.Text())
		}
		if name == "" {
			// «Пояснение» (label) — просто текст на странице курса
			name = truncate(strings.Join(strings.Fields(s.Find(".description, .contentwithoutlink, .activity-altcontent").First().Text()), " "), 80)
		}
		typ := ""
		for _, cls := range strings.Fields(s.AttrOr("class", "")) {
			if strings.HasPrefix(cls, "modtype_") {
				typ = strings.TrimPrefix(cls, "modtype_")
			}
		}
		href := s.Find("a.aalink").First().AttrOr("href", "")
		if href == "" {
			href = s.Find(`a[href*="/mod/"]`).First().AttrOr("href", "")
		}
		section := s.Closest("li.section, li.course-section")
		secName := strings.TrimSpace(section.Find(".sectionname").First().Text())
		if secName == "" {
			secName = strings.TrimSpace(section.AttrOr("data-sectionname", ""))
		}
		acts[id] = storage.Activity{ID: id, Name: name, Type: typ, Section: secName, URL: href}
	})
	if len(acts) == 0 && !bytes.Contains(body, []byte("course-content")) {
		return nil, fmt.Errorf("СДО: не удалось разобрать страницу курса %d", courseID)
	}
	return acts, nil
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// ShortCourseName превращает «Алгоритмы и структуры данных_Зачет (часть 1/3) [I.26-27]»
// в «Алгоритмы и структуры данных».
func ShortCourseName(full string) string {
	name := full
	if i := strings.Index(name, "_"); i > 0 {
		name = name[:i]
	}
	if i := strings.Index(name, " ["); i > 0 {
		name = name[:i]
	}
	return strings.TrimSpace(name)
}

// TypeName — русское название типа элемента курса.
func TypeName(t string) string {
	switch t {
	case "assign":
		return "задание"
	case "quiz":
		return "тест"
	case "resource":
		return "файл"
	case "folder":
		return "папка"
	case "url":
		return "ссылка"
	case "page":
		return "страница"
	case "forum":
		return "форум"
	case "label":
		return "пояснение"
	case "feedback":
		return "опрос"
	case "webinars", "bigbluebuttonbn":
		return "вебинар"
	case "lesson":
		return "лекция"
	case "book":
		return "книга"
	case "glossary":
		return "глоссарий"
	case "workshop":
		return "семинар"
	case "choice":
		return "выбор"
	case "attendance":
		return "посещаемость"
	}
	return t
}
