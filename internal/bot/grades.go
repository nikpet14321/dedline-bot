package bot

// Новые оценки и уведомления СДО — владельцу в личку.

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dedline-bot/internal/sdo"
	"dedline-bot/internal/storage"
)

// sdoUsable — есть живая сессия СДО (иначе о ней уже позаботилась проверка дедлайнов).
func (b *Bot) sdoUsable() bool {
	if !b.hasSession() {
		return false
	}
	var dead bool
	b.store.View(func(s *storage.State) { dead = s.SessionDead })
	return !dead
}

// ---------- уведомления ----------

func (b *Bot) checkNotifications(ctx context.Context) {
	if !b.sdoUsable() {
		return
	}
	list, err := b.sdo.Notifications(ctx, 20)
	if err != nil {
		b.handleErr(ctx, "уведомления", err)
		return
	}
	b.clearErr(ctx, "уведомления", true)

	var fresh []sdo.Notification
	b.store.Update(func(s *storage.State) {
		first := s.NotifSeen == 0
		maxID := s.NotifSeen
		for _, n := range list {
			if n.ID > maxID {
				maxID = n.ID
			}
			if !first && n.ID > s.NotifSeen && !sdo.IsReminderNotification(n) {
				fresh = append(fresh, n)
			}
		}
		if maxID == 0 {
			maxID = 1 // уведомлений ещё не было — дальше любое новое будет новым
		}
		s.NotifSeen = maxID
		s.Week.Notifications += len(fresh)
	})
	if len(fresh) == 0 {
		return
	}
	sort.Slice(fresh, func(i, j int) bool { return fresh[i].ID < fresh[j].ID })
	var sb strings.Builder
	if len(fresh) == 1 {
		sb.WriteString("🔔 <b>Уведомление СДО</b>")
	} else {
		fmt.Fprintf(&sb, "🔔 <b>Уведомления СДО</b> (%d)", len(fresh))
	}
	for _, n := range fresh {
		subject := clean(plainText(n.Subject))
		text := clean(plainText(n.SmallMessage))
		if text == "" {
			text = clean(plainText(n.FullMessage))
		}
		fmt.Fprintf(&sb, "\n\n<b>%s</b>", esc(subject))
		if text != "" && text != subject {
			sb.WriteString("\n" + esc(cutRunes(text, 500)))
		}
		if strings.HasPrefix(n.ContextURL, "http") {
			name := clean(n.ContextURLName)
			if name == "" {
				name = "Открыть в СДО"
			}
			fmt.Fprintf(&sb, "\n🔗 <a href=\"%s\">%s</a>", esc(n.ContextURL), esc(name))
		}
	}
	b.noticeOwner(ctx, tellBell, sb.String(), nil)
}

func clean(s string) string { return strings.Join(strings.Fields(s), " ") }

var tagRe = regexp.MustCompile(`<[^>]*>`)

// plainText — текст без HTML-тегов и сущностей (&quot; → ").
func plainText(s string) string {
	s = strings.NewReplacer("<br>", "\n", "<br/>", "\n", "<br />", "\n", "</p>", "\n").Replace(s)
	return html.UnescapeString(tagRe.ReplaceAllString(s, ""))
}

func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

// ---------- оценки ----------

func hasGrade(g string) bool { return g != "" && g != "-" && g != "–" }

// gradeText — «<b>12,5</b> / 20» (максимум берётся из диапазона «0–20»).
func gradeText(it storage.GradeItem) string {
	t := "<b>" + esc(it.Grade) + "</b>"
	r := strings.ReplaceAll(it.Range, "–", "-")
	if i := strings.LastIndex(r, "-"); i >= 0 && i < len(r)-1 {
		t += " / " + esc(strings.TrimSpace(r[i+1:]))
	} else if it.Range != "" {
		t += " (" + esc(it.Range) + ")"
	}
	return t
}

func gradeName(it storage.GradeItem) string {
	name := esc(it.Name)
	if it.URL != "" {
		name = fmt.Sprintf(`<a href="%s">%s</a>`, esc(it.URL), name)
	}
	if it.Total {
		name = "Σ " + name
	}
	return name
}

// diffGrades — что поменялось в оценках курса (в порядке строк отчёта). n — сколько из этого новых оценок за работы.
func diffGrades(old, cur map[string]storage.GradeItem, order []string) (lines []string, n int) {
	for _, id := range order {
		nw := cur[id]
		od, existed := old[id]
		switch {
		case existed && od.Grade == nw.Grade:
			continue
		case hasGrade(nw.Grade) && hasGrade(od.Grade):
			lines = append(lines, fmt.Sprintf("✏️ %s: %s (было %s)", gradeName(nw), gradeText(nw), esc(od.Grade)))
		case hasGrade(nw.Grade):
			lines = append(lines, fmt.Sprintf("🆕 %s: %s", gradeName(nw), gradeText(nw)))
		case existed && hasGrade(od.Grade):
			lines = append(lines, fmt.Sprintf("➖ %s: оценку убрали (было %s)", gradeName(nw), esc(od.Grade)))
		default:
			continue // новый элемент без оценки — неинтересно
		}
		if !nw.Total {
			n++
		}
	}
	return lines, n
}

func (b *Bot) checkGrades(ctx context.Context) {
	if !b.sdoUsable() {
		return
	}
	var courses []storage.Course
	b.store.View(func(s *storage.State) {
		for _, c := range s.Courses {
			courses = append(courses, storage.Course{ID: c.ID, Name: c.Name})
		}
	})
	if len(courses) == 0 {
		return // список курсов появится после проверки курсов
	}
	sort.Slice(courses, func(i, j int) bool { return courses[i].Name < courses[j].Name })

	type result struct {
		course storage.Course
		items  []sdo.GradeItem
	}
	var results []result
	for i, c := range courses {
		if i > 0 {
			select { // не долбим СДО: пауза между курсами
			case <-ctx.Done():
				return
			case <-time.After(b.jitter(2 * time.Second)):
			}
		}
		items, err := b.sdo.CourseGrades(ctx, c.ID)
		if err != nil {
			if errors.Is(err, sdo.ErrSessionExpired) {
				b.handleErr(ctx, "оценки", err)
				return
			}
			log.Printf("оценки курса %d: %v", c.ID, err)
			continue
		}
		results = append(results, result{c, items})
	}

	var msgs []string
	b.store.Update(func(s *storage.State) {
		s.LastGradesCheck = time.Now()
		for _, r := range results {
			id := strconv.FormatInt(r.course.ID, 10)
			cur := map[string]storage.GradeItem{}
			var order []string
			for _, it := range r.items {
				cur[it.ID] = storage.GradeItem{Name: it.Name, Grade: it.Grade, Range: it.Range, URL: it.URL, Total: it.Total}
				order = append(order, it.ID)
			}
			old, seen := s.Grades[id]
			s.Grades[id] = cur
			if !seen {
				continue // первый раз видим курс — только запоминаем
			}
			lines, n := diffGrades(old, cur, order)
			if len(lines) == 0 {
				continue
			}
			s.Week.NewGrades += n
			link := fmt.Sprintf("%s/grade/report/user/index.php?id=%d", b.cfg.SDOURL, r.course.ID)
			msgs = append(msgs, fmt.Sprintf("📚 <a href=\"%s\"><b>%s</b></a>\n%s", esc(link), esc(r.course.Name), strings.Join(lines, "\n")))
		}
	})
	b.clearErr(ctx, "оценки", true)
	if len(msgs) > 0 {
		b.noticeOwner(ctx, tellGrades, "📊 <b>Оценки в СДО</b>\n\n"+strings.Join(msgs, "\n\n"), nil)
	}
}
