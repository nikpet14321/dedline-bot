package sdo

// Уведомления СДО («колокольчик») и оценки из «Отчёта по пользователю» курса.
// API оценок у МИРЭА выключен (servicenotavailable), поэтому оценки читаются из HTML.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

// Notification — уведомление СДО.
type Notification struct {
	ID             int64  `json:"id"`
	Subject        string `json:"subject"`
	SmallMessage   string `json:"smallmessage"`
	FullMessage    string `json:"fullmessage"`
	ContextURL     string `json:"contexturl"`
	ContextURLName string `json:"contexturlname"`
	TimeCreated    int64  `json:"timecreated"`
	Component      string `json:"component"`
	EventType      string `json:"eventtype"`
}

func (c *Client) uid(ctx context.Context) (int64, error) {
	c.mu.Lock()
	id := c.userID
	c.mu.Unlock()
	if id != 0 {
		return id, nil
	}
	if err := c.Check(ctx); err != nil {
		return 0, err
	}
	c.mu.Lock()
	id = c.userID
	c.mu.Unlock()
	if id == 0 {
		return 0, errors.New("СДО: не удалось узнать id пользователя")
	}
	return id, nil
}

// Notifications — последние уведомления, сначала новые. В СДО ничего не меняет (прочитанными не помечает).
func (c *Client) Notifications(ctx context.Context, limit int) ([]Notification, error) {
	uid, err := c.uid(ctx)
	if err != nil {
		return nil, err
	}
	var r struct {
		Notifications []Notification `json:"notifications"`
	}
	err = c.call(ctx, "message_popup_get_popup_notifications", map[string]any{
		"useridto": uid, "newestfirst": true, "limit": limit, "offset": 0,
	}, &r)
	return r.Notifications, err
}

// IsReminderNotification — напоминание о сроке/открытии, которое и так дублирует бот.
func IsReminderNotification(n Notification) bool {
	t := n.EventType
	return strings.HasSuffix(t, "_due_soon") || strings.HasSuffix(t, "_due_digest") ||
		strings.HasSuffix(t, "_open_soon") || strings.HasSuffix(t, "_overdue") ||
		strings.HasSuffix(t, "_overdue_digest") || t == "calendar_reminder"
}

// GradeItem — строка «Отчёта по пользователю».
type GradeItem struct {
	ID    string `json:"id"` // id элемента оценивания
	Name  string `json:"name"`
	Grade string `json:"grade"` // «12,5», «-» — нет оценки
	Range string `json:"range"` // «0–20»
	URL   string `json:"url,omitempty"`
	Total bool   `json:"total,omitempty"` // итог категории или курса
}

var (
	gradeRowRe = regexp.MustCompile(`^row_(\d+)_\d+$`)
	spacesRe   = regexp.MustCompile(`\s+`)
)

func clean(s string) string { return strings.TrimSpace(spacesRe.ReplaceAllString(s, " ")) }

// CourseGrades читает оценки курса. Если отчёта нет (нет доступа, курс без оценок) — пустой список без ошибки.
func (c *Client) CourseGrades(ctx context.Context, courseID int64) ([]GradeItem, error) {
	body, err := c.getPage(ctx, fmt.Sprintf("/grade/report/user/index.php?id=%d", courseID))
	if err != nil {
		return nil, err
	}
	return ParseGrades(body)
}

// ParseGrades разбирает таблицу table.user-grade.
func ParseGrades(body []byte) ([]GradeItem, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	var items []GradeItem
	doc.Find("table.user-grade tr").Each(func(_ int, tr *goquery.Selection) {
		th := tr.Find("th.column-itemname").First()
		gradeTD := tr.Find("td.column-grade").First()
		if th.Length() == 0 || gradeTD.Length() == 0 {
			return
		}
		id, _ := th.Attr("id")
		m := gradeRowRe.FindStringSubmatch(id)
		if m == nil {
			return
		}
		name := th.Clone()
		name.Find(".accesshide, .sr-only, .visually-hidden, script, style").Remove()
		it := GradeItem{
			ID:    m[1],
			Name:  clean(html.UnescapeString(name.Text())),
			Grade: clean(gradeTD.Text()),
			Range: clean(tr.Find("td.column-range").First().Text()),
			Total: th.HasClass("baggt") || th.HasClass("baggb"),
		}
		if a := th.Find("a[href]").First(); a.Length() > 0 {
			href, _ := a.Attr("href")
			if strings.HasPrefix(href, "http") {
				it.URL = href
			}
		}
		if it.Name == "" {
			it.Name = "Без названия"
		}
		items = append(items, it)
	})
	return items, nil
}
