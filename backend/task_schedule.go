package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// 任务类型与周期规则（0.1.26 起，0.1.28 增加按周期完成记录）：
//   - schedule（默认）：原有任务，按 startAt/dueAt 设定的时间范围触发；
//   - periodic：按每日/每周/每月/每年重复触发，可配生效起止日期与启用状态。
//     每周期独立打卡，历史存于 TodoTask.Completions（date -> doneAt/doneNote），
//     不再使用单次布尔 done 作为周期任务的完成状态。
//
// 特殊日期约定（与前端 ui/app.js 保持同一套规则）：
//   - 每月 31 号 / 每年 2 月 29 号在短月或非闰年落到当月最后一天；
//   - 严格校验 YYYY-MM-DD 与 HH:MM，拒绝 2 月 30 等非法日期；
//   - 生效起止日期含首尾，start > end 视为非法。

const (
	TaskTypeSchedule  = "schedule"
	TaskTypePeriodic  = "periodic"
	RepeatDaily       = "daily"
	RepeatWeekly      = "weekly"
	RepeatMonthly     = "monthly"
	RepeatYearly      = "yearly"
	MaxOccurrenceDays = 3660 // 防止超大区间拖垮侧车（10 年）
)

// TodoCompletion 是周期任务某一周期日的完成记录（每次打卡一条，含可选备注）。
type TodoCompletion struct {
	Date     string `json:"date"`               // 周期日 YYYY-MM-DD
	DoneAt   string `json:"doneAt"`             // 完成时间（ISO）
	DoneNote string `json:"doneNote,omitempty"` // 该次完成备注
}

func normalizeTaskType(s string) string {
	if s == TaskTypePeriodic {
		return TaskTypePeriodic
	}
	return TaskTypeSchedule
}

// parseStrictDate 只接受严格 YYYY-MM-DD（拒绝 2026-2-3、2026-02-30 等）。
func parseStrictDate(s string) (time.Time, error) {
	if len(s) != 10 || s[4] != '-' || s[7] != '-' {
		return time.Time{}, fmt.Errorf("日期格式须为 YYYY-MM-DD：%q", s)
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil || t.Format("2006-01-02") != s {
		return time.Time{}, fmt.Errorf("非法日期：%q", s)
	}
	return t, nil
}

// parseRepeatTime 只接受严格 HH:MM（00:00 ~ 23:59）。
func parseRepeatTime(s string) (int, int, error) {
	if len(s) != 5 || s[2] != ':' {
		return 0, 0, fmt.Errorf("执行时间格式须为 HH:MM：%q", s)
	}
	var hh, mm int
	if _, err := fmt.Sscanf(s, "%02d:%02d", &hh, &mm); err != nil {
		return 0, 0, fmt.Errorf("执行时间格式须为 HH:MM：%q", s)
	}
	if hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, 0, fmt.Errorf("执行时间超出范围：%q", s)
	}
	return hh, mm, nil
}

func daysInMonth(y int, m time.Month) int {
	return time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// clampMonthDay 把期望日 clamp 到当月最后一天（月末/闰年处理）。
func clampMonthDay(y int, m time.Month, want int) int {
	if want < 1 {
		return 1
	}
	if max := daysInMonth(y, m); want > max {
		return max
	}
	return want
}

// normalizePeriodicFields 规整周期字段并校验，返回可读错误。
func normalizePeriodicFields(t *TodoTask) error {
	t.TaskType = TaskTypePeriodic
	t.Repeat = strings.TrimSpace(t.Repeat)
	if t.Repeat != RepeatDaily && t.Repeat != RepeatWeekly && t.Repeat != RepeatMonthly && t.Repeat != RepeatYearly {
		return fmt.Errorf("周期任务必须选择重复频率（每日/每周/每月/每年）")
	}
	t.RepeatTime = strings.TrimSpace(t.RepeatTime)
	if _, _, err := parseRepeatTime(t.RepeatTime); err != nil {
		return err
	}

	switch t.Repeat {
	case RepeatWeekly:
		seen := map[int]bool{}
		clean := make([]int, 0, 7)
		for _, w := range t.Weekdays {
			if w < 0 || w > 6 {
				return fmt.Errorf("星期取值须为 0（周日）~ 6（周六）")
			}
			if !seen[w] {
				seen[w] = true
				clean = append(clean, w)
			}
		}
		if len(clean) == 0 {
			return fmt.Errorf("每周重复至少选择一个星期几")
		}
		sort.Ints(clean)
		t.Weekdays = clean
		t.MonthDay, t.YearMonth, t.YearDay = 0, 0, 0
	case RepeatMonthly:
		if t.MonthDay < 1 || t.MonthDay > 31 {
			return fmt.Errorf("每月重复的日期须为 1 ~ 31")
		}
		t.Weekdays, t.YearMonth, t.YearDay = nil, 0, 0
	case RepeatYearly:
		if t.YearMonth < 1 || t.YearMonth > 12 {
			return fmt.Errorf("每年重复的月份须为 1 ~ 12")
		}
		if t.YearDay < 1 || t.YearDay > 31 {
			return fmt.Errorf("每年重复的日期须为 1 ~ 31")
		}
		// 以闰年 2000 为基准校验月日合法性：允许 2/29，拒绝 2/30、4/31 等。
		if !isLegalYearDay(t.YearMonth, t.YearDay) {
			return fmt.Errorf("非法的每年月日：%d 月 %d 日", t.YearMonth, t.YearDay)
		}
		t.Weekdays, t.MonthDay = nil, 0
	default: // daily
		t.Weekdays, t.MonthDay, t.YearMonth, t.YearDay = nil, 0, 0, 0
	}

	t.EffectStart = strings.TrimSpace(t.EffectStart)
	t.EffectEnd = strings.TrimSpace(t.EffectEnd)
	var sDate, eDate time.Time
	if t.EffectStart != "" {
		var err error
		if sDate, err = parseStrictDate(t.EffectStart); err != nil {
			return fmt.Errorf("生效开始日期无效：%w", err)
		}
	}
	if t.EffectEnd != "" {
		var err error
		if eDate, err = parseStrictDate(t.EffectEnd); err != nil {
			return fmt.Errorf("生效结束日期无效：%w", err)
		}
	}
	if t.EffectStart != "" && t.EffectEnd != "" && sDate.After(eDate) {
		return fmt.Errorf("生效开始日期不能晚于结束日期")
	}
	return nil
}

func isLegalYearDay(month, day int) bool {
	if month < 1 || month > 12 || day < 1 || day > 31 {
		return false
	}
	max := daysInMonth(2000, time.Month(month)) // 2000 是闰年，允许 2/29
	return day <= max
}

// migratePeriodicCompletion 把旧版周期任务的单次 done 迁移为一条 completion（幂等）。
// 0.1.28 起周期任务的完成状态由 Completions 决定，done/doneAt/doneNote 恒清空。
func migratePeriodicCompletion(t *TodoTask, now time.Time) {
	if normalizeTaskType(t.TaskType) != TaskTypePeriodic {
		return
	}
	if t.Done && len(t.Completions) == 0 {
		day := currentPeriodDay(*t, now)
		doneAt := ""
		if t.DoneAt != nil {
			doneAt = *t.DoneAt
		}
		note := ""
		if t.DoneNote != nil {
			note = *t.DoneNote
		}
		if doneAt != "" {
			if dt, ok := parseTaskMoment(doneAt, now.Location()); ok {
				day = dt.Format("2006-01-02")
			}
		} else {
			doneAt = now.Format(time.RFC3339)
		}
		t.Completions = []TodoCompletion{{Date: day, DoneAt: doneAt, DoneNote: note}}
	}
	t.Done = false
	t.DoneAt = nil
	t.DoneNote = nil
}

// normalizeTodoTask 统一两类任务的字段与默认值（旧数据无 taskType → schedule，enabled 默认 true）。
func normalizeTodoTask(t *TodoTask) error {
	if t == nil {
		return fmt.Errorf("任务为空")
	}
	t.TaskType = normalizeTaskType(t.TaskType)
	if t.TaskType == TaskTypeSchedule {
		// 定时任务保留原有 startAt/dueAt 时间范围语义，忽略周期字段，恒为启用。
		t.Repeat, t.RepeatTime, t.EffectStart, t.EffectEnd = "", "", "", ""
		t.Weekdays, t.MonthDay, t.YearMonth, t.YearDay = nil, 0, 0, 0
		t.Completions = nil
		t.Enabled = true
		return nil
	}
	migratePeriodicCompletion(t, time.Now())
	cs, err := normalizeCompletions(t.Completions)
	if err != nil {
		return err
	}
	t.Completions = cs
	return normalizePeriodicFields(t)
}

// periodicOccursOn 判断周期任务在 date（按本地日历日）是否命中一次执行。
// 含启用状态、生效起止日期（闭区间）与周期参数；月末/闰年按 clamp 规则落位。
func periodicOccursOn(t TodoTask, date time.Time) bool {
	if normalizeTaskType(t.TaskType) != TaskTypePeriodic || !t.Enabled {
		return false
	}
	dayStr := date.Format("2006-01-02")
	if t.EffectStart != "" && dayStr < t.EffectStart {
		return false
	}
	if t.EffectEnd != "" && dayStr > t.EffectEnd {
		return false
	}
	y, m, d := date.Date()
	switch t.Repeat {
	case RepeatDaily:
		return true
	case RepeatWeekly:
		for _, w := range t.Weekdays {
			if w == int(date.Weekday()) {
				return true
			}
		}
		return false
	case RepeatMonthly:
		return t.MonthDay >= 1 && d == clampMonthDay(y, m, t.MonthDay)
	case RepeatYearly:
		if int(m) != t.YearMonth {
			return false
		}
		return t.YearDay >= 1 && d == clampMonthDay(y, m, t.YearDay)
	}
	return false
}

// parseTaskMoment 兼容 RFC3339 与前端本地时间串 YYYY-MM-DDTHH:MM(:SS)；无时区串按本地时区解释。
func parseTaskMoment(s string, loc *time.Location) (time.Time, bool) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02T15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// taskTriggerAt 统一两类任务的「当前是否触发」判断：
//   - 定时任务：当前时间落在 [startAt, dueAt] 范围内（空端视为不限）；
//   - 周期任务：今日命中周期且在生效范围内，且当前时间 >= 当日执行时间。
func taskTriggerAt(t TodoTask, now time.Time) bool {
	if normalizeTaskType(t.TaskType) == TaskTypeSchedule {
		if t.StartAt != nil && *t.StartAt != "" {
			if st, ok := parseTaskMoment(*t.StartAt, now.Location()); ok && now.Before(st) {
				return false
			}
		}
		if t.DueAt != nil && *t.DueAt != "" {
			if du, ok := parseTaskMoment(*t.DueAt, now.Location()); ok && now.After(du) {
				return false
			}
		}
		return true
	}
	if !periodicOccursOn(t, now) {
		return false
	}
	hh, mm, err := parseRepeatTime(t.RepeatTime)
	if err != nil {
		return false
	}
	ny, nm, nd := now.Date()
	scheduled := time.Date(ny, nm, nd, hh, mm, 0, 0, now.Location())
	return !now.Before(scheduled)
}

func nullInt(n int) any {
	if n == 0 {
		return nil
	}
	return n
}

func weekdaysJSON(ws []int) any {
	if len(ws) == 0 {
		return nil
	}
	b, err := json.Marshal(ws)
	if err != nil {
		return nil
	}
	return string(b)
}

// periodicOccurrences 列出 [from, to] 区间内周期任务的命中日期（YYYY-MM-DD）。
func periodicOccurrences(t TodoTask, from, to time.Time) []string {
	out := []string{}
	if normalizeTaskType(t.TaskType) != TaskTypePeriodic || !t.Enabled || to.Before(from) {
		return out
	}
	d := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, from.Location())
	end := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, to.Location())
	limit := 0
	for !d.After(end) && limit < MaxOccurrenceDays {
		if periodicOccursOn(t, d) {
			out = append(out, d.Format("2006-01-02"))
		}
		d = d.AddDate(0, 0, 1)
		limit++
	}
	return out
}

// currentPeriodDay 返回 now 所在周期（<= now 的最近命中日，YYYY-MM-DD）。
// 若尚未进入任何周期（例如生效期在未来），返回 now 之后的第一个命中日，
// 使「尚未开始」的周期任务不会误判为进行中。
func currentPeriodDay(t TodoTask, now time.Time) string {
	for i := 0; i < 366; i++ {
		d := now.AddDate(0, 0, -i)
		if periodicOccursOn(t, d) {
			return d.Format("2006-01-02")
		}
	}
	d := now.AddDate(0, 0, 1)
	for i := 0; i < MaxOccurrenceDays; i++ {
		if periodicOccursOn(t, d) {
			return d.Format("2006-01-02")
		}
		d = d.AddDate(0, 0, 1)
	}
	return now.Format("2006-01-02")
}

// normalizeCompletions 校验并规整周期任务的完成记录：严格日期、按日期去重升序。
func normalizeCompletions(list []TodoCompletion) ([]TodoCompletion, error) {
	if len(list) == 0 {
		return nil, nil
	}
	byDate := map[string]TodoCompletion{}
	for _, c := range list {
		if _, err := parseStrictDate(c.Date); err != nil {
			return nil, fmt.Errorf("完成记录日期无效：%w", err)
		}
		doneAt := strings.TrimSpace(c.DoneAt)
		if doneAt == "" {
			doneAt = c.Date + "T00:00:00"
		}
		byDate[c.Date] = TodoCompletion{Date: c.Date, DoneAt: doneAt, DoneNote: strings.TrimSpace(c.DoneNote)}
	}
	dates := make([]string, 0, len(byDate))
	for d := range byDate {
		dates = append(dates, d)
	}
	sort.Strings(dates)
	out := make([]TodoCompletion, 0, len(dates))
	for _, d := range dates {
		out = append(out, byDate[d])
	}
	return out, nil
}

// hasCompletionOn 判断指定周期日是否已有完成记录。
func hasCompletionOn(t TodoTask, day string) bool {
	for _, c := range t.Completions {
		if c.Date == day {
			return true
		}
	}
	return false
}
