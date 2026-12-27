package bot

// Служебное: резервные копии состояния и еженедельный отчёт владельцу.

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"dedline-bot/internal/sdo"
	"dedline-bot/internal/storage"
)

const (
	backupsKeep  = 7           // сколько дневных копий state.json хранить
	reportDay    = time.Sunday // когда присылать недельный отчёт
	reportAtHour = 20          // …и во сколько
)

// housekeeping вызывается перед каждой проверкой дедлайнов (примерно раз в 10 минут).
func (b *Bot) housekeeping(ctx context.Context) {
	b.touchAlive(ctx)
	b.flushQueued(ctx)
	b.remindExams(ctx)
	b.remindClasses(ctx)
	b.maybeSurvey(ctx)
	b.maybeBackup(ctx)
	b.maybeWeeklyReport(ctx)
}

// maybeBackup раз в день сохраняет копию состояния (backups/state-ГГГГ-ММ-ДД.json).
func (b *Bot) maybeBackup(ctx context.Context) {
	path, err := b.store.Backup(b.now(), backupsKeep)
	if err != nil {
		b.handleErr(ctx, "резервная копия", err)
		return
	}
	if path != "" {
		log.Printf("резервная копия состояния: %s", path)
	}
}

// reportPoint — последний наступивший момент отчёта (воскресенье 20:00).
func reportPoint(now time.Time) time.Time {
	back := (int(now.Weekday()) - int(reportDay) + 7) % 7
	d := now.AddDate(0, 0, -back)
	p := time.Date(d.Year(), d.Month(), d.Day(), reportAtHour, 0, 0, 0, now.Location())
	if p.After(now) {
		p = p.AddDate(0, 0, -7)
	}
	return p
}

// maybeWeeklyReport присылает владельцу отчёт за неделю. Если бот был выключен в воскресенье
// вечером, отчёт придёт при первом запуске после этого.
func (b *Bot) maybeWeeklyReport(ctx context.Context) {
	now := b.now()
	point := reportPoint(now)
	var send bool
	var week storage.WeekStats
	b.store.Update(func(s *storage.State) {
		if s.LastWeeklyReport.IsZero() { // первый запуск: начинаем считать с этого момента
			s.LastWeeklyReport = now
			s.Week = storage.WeekStats{Since: now}
			return
		}
		if !s.LastWeeklyReport.Before(point) {
			return
		}
		send = true
		week = s.Week // счётчики заменяются новыми, так что старые карты больше никто не трогает
		if week.Since.IsZero() {
			week.Since = s.LastWeeklyReport
		}
		s.Week = storage.WeekStats{Since: now}
		s.LastWeeklyReport = now
	})
	if send {
		b.noticeOwner(ctx, tellReport, b.weeklyReportText(week, now), nil)
	}
}

func (b *Bot) weeklyReportText(w storage.WeekStats, now time.Time) string {
	loc := b.cfg.Location
	var sb strings.Builder
	fmt.Fprintf(&sb, "📈 <b>Отчёт за неделю</b> (%s – %s)\n", w.Since.In(loc).Format("02.01"), now.Format("02.01"))

	sb.WriteString("\n<b>СДО</b>\n")
	fmt.Fprintf(&sb, "• новых заданий: %d, переносов срока: %d, пропало из календаря: %d\n", w.NewDeadlines, w.Moved, w.Removed)
	fmt.Fprintf(&sb, "• напоминаний в группу: %d\n", w.Reminders)
	fmt.Fprintf(&sb, "• изменений в курсах: %d\n", w.CourseChanges)
	fmt.Fprintf(&sb, "• новых оценок: %d, уведомлений СДО: %d\n", w.NewGrades, w.Notifications)
	fmt.Fprintf(&sb, "\n<b>Расписание</b>: изменений %d\n", w.ScheduleChanges)

	sb.WriteString("\n<b>Работа бота</b>\n")
	// Доля времени «на связи»: сколько проверок дедлайнов было против ожидаемого.
	if span := now.Sub(w.Since); b.cfg.DeadlineInterval > 0 && span > time.Hour {
		done := w.Checks["дедлайны"] + w.Errors["дедлайны"]
		expected := float64(span) / float64(b.cfg.DeadlineInterval)
		pct := int(100*float64(done)/expected + 0.5)
		if pct > 100 {
			pct = 100
		}
		mark := "✅"
		if pct < 90 {
			mark = "⚠️"
		}
		fmt.Fprintf(&sb, "• %s бот был на связи ~%d%% времени (проверок дедлайнов: %d)\n", mark, pct, done)
	}
	keys := map[string]bool{}
	for k := range w.Checks {
		keys[k] = true
	}
	for k := range w.Errors {
		keys[k] = true
	}
	var names []string
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	var failed []string
	for _, k := range names {
		if w.Errors[k] > 0 {
			failed = append(failed, fmt.Sprintf("%s %d из %d", esc(k), w.Errors[k], w.Errors[k]+w.Checks[k]))
		}
	}
	if len(failed) > 0 {
		fmt.Fprintf(&sb, "• неудачных проверок: %s\n", strings.Join(failed, ", "))
	} else {
		sb.WriteString("• неудачных проверок не было\n")
	}
	if w.Downtimes > 0 {
		fmt.Fprintf(&sb, "• ⚠️ перерывов в работе: %d, всего ≈ %s (последний: %s)\n", w.Downtimes,
			humanLeft(time.Duration(w.DowntimeSec)*time.Second), b.lastDownText())
	}
	fmt.Fprintf(&sb, "• сам перезаходил в СДО через SSO: %d %s\n", w.Relogins, plural(w.Relogins, "раз", "раза", "раз"))
	if w.SessionLost > 0 {
		fmt.Fprintf(&sb, "• ⚠️ сессия СДО терялась и нужна была cookie: %d %s\n", w.SessionLost, plural(w.SessionLost, "раз", "раза", "раз"))
	}

	var sessDead bool
	var st storage.State
	b.store.View(func(s *storage.State) {
		sessDead = s.SessionDead || b.sdo.Session() == ""
		st.SSODead, st.LastRelogin = s.SSODead, s.LastRelogin
	})
	sess := "✅ работает"
	if sessDead {
		sess = "❌ нет (пришли /cookie)"
	}
	fmt.Fprintf(&sb, "\n<b>Сейчас</b>\n• сессия СДО: %s\n• автоперезаход: %s\n", sess, b.ssoStatus(&st))
	if exp := sdo.SSOExpiry(b.sdo.SSO()); !exp.IsZero() && exp.Sub(now) < 7*24*time.Hour && exp.After(now) {
		fmt.Fprintf(&sb, "• ⏳ сессия SSO закончится %s — обнови заранее: /sso\n", exp.In(loc).Format("02.01 в 15:04"))
	}
	if bk := b.store.Backups(); len(bk) > 0 {
		fmt.Fprintf(&sb, "• резервных копий: %d (последняя %s)\n", len(bk), backupDate(bk[len(bk)-1]))
	}

	// Что ждёт на следующей неделе.
	weekEnd := now.Add(7 * 24 * time.Hour)
	nDL := 0
	for _, d := range b.futureDeadlines() {
		if d.Time <= weekEnd.Unix() {
			nDL++
		}
	}
	lessons, _ := b.scheduleData()
	nCtl := len(upcomingControls(lessons, now, loc, 7))
	fmt.Fprintf(&sb, "\n<b>На ближайшей неделе</b>: дедлайнов %d", nDL)
	if nCtl > 0 {
		fmt.Fprintf(&sb, ", зачётов/экзаменов/консультаций %d (/exams)", nCtl)
	}
	return sb.String()
}

// backupDate: «state-2026-12-14.json» → «14.12».
func backupDate(name string) string {
	d := backupDay(name)
	if t, err := time.Parse("2006-01-02", d); err == nil {
		return t.Format("02.01")
	}
	return d
}

func backupDay(name string) string {
	return strings.TrimSuffix(strings.TrimPrefix(name, "state-"), ".json")
}

// backupOld — копии нет ни за сегодня, ни за вчера, хотя бот делает их каждый день.
func backupOld(name string, now time.Time) bool {
	return backupDay(name) < now.AddDate(0, 0, -1).Format("2006-01-02")
}
