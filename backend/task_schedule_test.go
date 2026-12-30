package main

import (
	"testing"
	"time"
)

func strPtr(s string) *string { return &s }

func TestNormalizeLegacyTaskAsSchedule(t *testing.T) {
	tk := TodoTask{ID: "t1", Title: "旧任务", StartAt: strPtr("2026-12-01T09:00"), DueAt: strPtr("2026-12-02T18:00")}
	if err := normalizeTodoTask(&tk); err != nil {
		t.Fatalf("旧任务应默认合法：%v", err)
	}
	if tk.TaskType != TaskTypeSchedule || !tk.Enabled {
		t.Fatalf("旧任务应默认 schedule+enabled，实得 %s/%v", tk.TaskType, tk.Enabled)
	}
	if tk.Repeat != "" || tk.RepeatTime != "" {
		t.Fatalf("定时任务不应带周期字段：%+v", tk)
	}
}

func TestPeriodicValidation(t *testing.T) {
	base := func() TodoTask {
		return TodoTask{TaskType: TaskTypePeriodic, Repeat: RepeatDaily, RepeatTime: "09:00", Enabled: true}
	}
	bad := []struct {
		name string
		mod  func(*TodoTask)
	}{
		{"缺频率", func(x *TodoTask) { x.Repeat = "" }},
		{"非法频率", func(x *TodoTask) { x.Repeat = "hourly" }},
		{"非法时间24", func(x *TodoTask) { x.RepeatTime = "24:00" }},
		{"非法时间格式", func(x *TodoTask) { x.RepeatTime = "9:00" }},
		{"星期越界", func(x *TodoTask) { x.Repeat, x.Weekdays = RepeatWeekly, []int{7} }},
		{"星期为空", func(x *TodoTask) { x.Repeat, x.Weekdays = RepeatWeekly, nil }},
		{"月日0", func(x *TodoTask) { x.Repeat, x.MonthDay = RepeatMonthly, 0 }},
		{"月日32", func(x *TodoTask) { x.Repeat, x.MonthDay = RepeatMonthly, 32 }},
		{"年月份13", func(x *TodoTask) { x.Repeat, x.YearMonth, x.YearDay = RepeatYearly, 13, 1 }},
		{"年2月30非法", func(x *TodoTask) { x.Repeat, x.YearMonth, x.YearDay = RepeatYearly, 2, 30 }},
		{"年4月31非法", func(x *TodoTask) { x.Repeat, x.YearMonth, x.YearDay = RepeatYearly, 4, 31 }},
		{"生效开始非法日期", func(x *TodoTask) { x.EffectStart = "2026-02-30" }},
		{"生效开始非补零", func(x *TodoTask) { x.EffectStart = "2026-2-3" }},
		{"生效结束非法日期", func(x *TodoTask) { x.EffectEnd = "2026-04-31" }},
		{"起止倒置", func(x *TodoTask) { x.EffectStart, x.EffectEnd = "2026-12-10", "2026-12-01" }},
	}
	for _, c := range bad {
		tk := base()
		c.mod(&tk)
		if err := normalizeTodoTask(&tk); err == nil {
			t.Errorf("%s：应校验失败，实得通过（%+v）", c.name, tk)
		}
	}
	// 合法：2/29 闰年、月末 31、起止同日、星期去重排序
	ok := []struct {
		name string
		mod  func(*TodoTask)
	}{
		{"年2/29", func(x *TodoTask) { x.Repeat, x.YearMonth, x.YearDay = RepeatYearly, 2, 29 }},
		{"每月31", func(x *TodoTask) { x.Repeat, x.MonthDay = RepeatMonthly, 31 }},
		{"同日起止", func(x *TodoTask) { x.EffectStart, x.EffectEnd = "2026-12-01", "2026-12-01" }},
	}
	for _, c := range ok {
		tk := base()
		c.mod(&tk)
		if err := normalizeTodoTask(&tk); err != nil {
			t.Errorf("%s：应合法，实得 %v", c.name, err)
		}
	}
	tk := TodoTask{TaskType: TaskTypePeriodic, Repeat: RepeatWeekly, RepeatTime: "00:00", Weekdays: []int{3, 1, 3}}
	if err := normalizeTodoTask(&tk); err != nil || len(tk.Weekdays) != 2 || tk.Weekdays[0] != 1 {
		t.Fatalf("星期应去重排序：[1,3]，实得 %v err=%v", tk.Weekdays, err)
	}
}

func TestPeriodicOccursOnSpecialDates(t *testing.T) {
	// 每月 31 号：短月落到最后一天
	monthly := TodoTask{TaskType: TaskTypePeriodic, Repeat: RepeatMonthly, MonthDay: 31, RepeatTime: "09:00", Enabled: true}
	cases := []struct {
		date string
		want bool
	}{
		{"2026-01-31", true},
		{"2026-02-28", true}, // 平年 2 月末
		{"2026-02-27", false},
		{"2024-02-29", true}, // 闰年 2 月末
		{"2026-04-30", true},
		{"2026-04-29", false},
	}
	for _, c := range cases {
		d, _ := parseStrictDate(c.date)
		if got := periodicOccursOn(monthly, d); got != c.want {
			t.Errorf("monthly31 %s：want=%v got=%v", c.date, c.want, got)
		}
	}

	// 每年 2/29：平年落 2/28，闰年落 2/29
	yearly := TodoTask{TaskType: TaskTypePeriodic, Repeat: RepeatYearly, YearMonth: 2, YearDay: 29, RepeatTime: "00:00", Enabled: true}
	for _, c := range []struct {
		date string
		want bool
	}{
		{"2026-02-28", true},
		{"2026-02-29", false}, // 非法日期，永不命中
		{"2024-02-28", false},
		{"2024-02-29", true},
		{"2026-03-01", false},
	} {
		d, _ := parseStrictDate(c.date)
		if got := periodicOccursOn(yearly, d); got != c.want {
			t.Errorf("yearly2/29 %s：want=%v got=%v", c.date, c.want, got)
		}
	}

	// 生效起止（闭区间）+ 启用状态
	weekly := TodoTask{
		TaskType: TaskTypePeriodic, Repeat: RepeatWeekly, Weekdays: []int{1}, RepeatTime: "10:00", Enabled: true,
		EffectStart: "2026-12-01", EffectEnd: "2026-12-15",
	}
	for _, c := range []struct {
		date string
		want bool
	}{
		{"2026-11-30", false}, // 周一起但早于生效
		{"2026-12-07", true},  // 周一且范围内
		{"2026-12-14", true},  // 周一且等于结束日
		{"2026-12-21", false}, // 周一但晚于结束
		{"2026-12-08", false}, // 周二
	} {
		d, _ := parseStrictDate(c.date)
		if got := periodicOccursOn(weekly, d); got != c.want {
			t.Errorf("weekly+range %s：want=%v got=%v", c.date, c.want, got)
		}
	}
	weekly.Enabled = false
	d, _ := parseStrictDate("2026-12-07")
	if periodicOccursOn(weekly, d) {
		t.Error("停用任务不应触发")
	}
}

func TestTaskTriggerAt(t *testing.T) {
	loc := time.Local
	// 定时任务：时间范围内触发
	sch := TodoTask{TaskType: TaskTypeSchedule, StartAt: strPtr("2026-12-01T09:00"), DueAt: strPtr("2026-12-01T18:00")}
	if taskTriggerAt(sch, time.Date(2026, 12, 1, 10, 0, 0, 0, loc)) != true {
		t.Error("定时：范围内应触发")
	}
	if taskTriggerAt(sch, time.Date(2026, 12, 1, 20, 0, 0, 0, loc)) != false {
		t.Error("定时：超期不应触发")
	}
	// 周期任务：每日 09:00，当日到点才触发
	per := TodoTask{TaskType: TaskTypePeriodic, Repeat: RepeatDaily, RepeatTime: "09:00", Enabled: true}
	if taskTriggerAt(per, time.Date(2026, 12, 1, 8, 59, 0, 0, loc)) != false {
		t.Error("周期：未到执行时间不应触发")
	}
	if taskTriggerAt(per, time.Date(2026, 12, 1, 9, 0, 0, 0, loc)) != true {
		t.Error("周期：到点应触发")
	}
}

func TestPeriodicOccurrences(t *testing.T) {
	tk := TodoTask{TaskType: TaskTypePeriodic, Repeat: RepeatMonthly, MonthDay: 31, RepeatTime: "00:00", Enabled: true}
	from, _ := parseStrictDate("2026-01-01")
	to, _ := parseStrictDate("2026-06-30")
	got := periodicOccurrences(tk, from, to)
	want := []string{"2026-01-31", "2026-02-28", "2026-03-31", "2026-04-30", "2026-05-31", "2026-06-30"}
	if len(got) != len(want) {
		t.Fatalf("命中数不符：want=%v got=%v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("命中[%d]不符：want=%s got=%s", i, want[i], got[i])
		}
	}
}

func TestPeriodicCompletionsAndMigration(t *testing.T) {
	// 旧版周期任务单次 done 迁移为一条 completion，且幂等
	legacy := TodoTask{
		TaskType: TaskTypePeriodic, Repeat: RepeatDaily, RepeatTime: "09:00", Enabled: true,
		Done: true, DoneAt: strPtr("2026-12-28T10:15:00"), DoneNote: strPtr("第一次完成"),
	}
	if err := normalizeTodoTask(&legacy); err != nil {
		t.Fatalf("旧周期任务迁移失败：%v", err)
	}
	if len(legacy.Completions) != 1 || legacy.Completions[0].Date != "2026-12-28" || legacy.Completions[0].DoneNote != "第一次完成" {
		t.Fatalf("迁移结果不符：%+v", legacy.Completions)
	}
	if legacy.Done || legacy.DoneAt != nil || legacy.DoneNote != nil {
		t.Fatalf("周期任务应清空单次 done 字段：%+v", legacy)
	}
	if err := normalizeTodoTask(&legacy); err != nil || len(legacy.Completions) != 1 {
		t.Fatalf("迁移应幂等：%+v err=%v", legacy.Completions, err)
	}

	// 多周期打卡：去重、按日期升序、备注各自保留
	tk := TodoTask{
		TaskType: TaskTypePeriodic, Repeat: RepeatDaily, RepeatTime: "09:00", Enabled: true,
		Completions: []TodoCompletion{
			{Date: "2026-12-29", DoneAt: "2026-12-29T09:05:00", DoneNote: "第二天"},
			{Date: "2026-12-28", DoneAt: "2026-12-28T09:01:00", DoneNote: "第一天"},
			{Date: "2026-12-28", DoneAt: "2026-12-28T10:00:00", DoneNote: "重复覆盖"},
		},
	}
	if err := normalizeTodoTask(&tk); err != nil {
		t.Fatalf("多次完成应合法：%v", err)
	}
	if len(tk.Completions) != 2 || tk.Completions[0].Date != "2026-12-28" || tk.Completions[0].DoneNote != "重复覆盖" || tk.Completions[1].Date != "2026-12-29" {
		t.Fatalf("完成记录应去重升序：%+v", tk.Completions)
	}
	if !hasCompletionOn(tk, "2026-12-29") || hasCompletionOn(tk, "2026-12-30") {
		t.Fatal("按周期日判定完成失败")
	}

	// 非法完成日期
	bad := TodoTask{TaskType: TaskTypePeriodic, Repeat: RepeatDaily, RepeatTime: "09:00", Enabled: true,
		Completions: []TodoCompletion{{Date: "2026-02-30", DoneAt: "2026-02-30T09:00:00"}}}
	if err := normalizeTodoTask(&bad); err == nil {
		t.Error("非法完成日期应被拒绝")
	}

	// 定时任务不带完成记录
	sch := TodoTask{TaskType: TaskTypeSchedule, Completions: []TodoCompletion{{Date: "2026-12-28"}}}
	if err := normalizeTodoTask(&sch); err != nil || len(sch.Completions) != 0 {
		t.Fatalf("定时任务应清空完成记录：%+v err=%v", sch.Completions, err)
	}
}

func TestCurrentPeriodDay(t *testing.T) {
	loc := time.Local
	daily := TodoTask{TaskType: TaskTypePeriodic, Repeat: RepeatDaily, RepeatTime: "09:00", Enabled: true}
	if got := currentPeriodDay(daily, time.Date(2026, 12, 29, 18, 0, 0, 0, loc)); got != "2026-12-29" {
		t.Fatalf("每日当前周期日 want=2026-12-29 got=%s", got)
	}
	weekly := TodoTask{TaskType: TaskTypePeriodic, Repeat: RepeatWeekly, Weekdays: []int{1}, RepeatTime: "09:00", Enabled: true}
	// 2026-12-28 是周一，12-29 是周二 → 当前周期仍属 12-28，直到下周一才推进
	if got := currentPeriodDay(weekly, time.Date(2026, 12, 29, 18, 0, 0, 0, loc)); got != "2026-12-28" {
		t.Fatalf("每周当前周期日 want=2026-12-28 got=%s", got)
	}
	if got := currentPeriodDay(weekly, time.Date(2027, 1, 4, 18, 0, 0, 0, loc)); got != "2027-01-04" {
		t.Fatalf("下周一应推进周期 want=2027-01-04 got=%s", got)
	}
	future := TodoTask{TaskType: TaskTypePeriodic, Repeat: RepeatDaily, RepeatTime: "09:00", Enabled: true,
		EffectStart: "2027-01-10"}
	if got := currentPeriodDay(future, time.Date(2026, 12, 29, 18, 0, 0, 0, loc)); got != "2027-01-10" {
		t.Fatalf("未生效任务当前周期日应为首个命中日 want=2027-01-10 got=%s", got)
	}
}

func TestRepeatFrequencySwitchCleanup(t *testing.T) {
	// 切换重复频率时旧频率的专属参数应被清理，完成记录保留且只按新频率命中。
	base := TodoTask{
		TaskType: TaskTypePeriodic, RepeatTime: "08:00", Enabled: true,
		Completions: []TodoCompletion{{Date: "2026-12-28", DoneAt: "2026-12-28T08:05:00", DoneNote: "历史"}},
	}
	cases := []struct {
		repeat    string
		weekdays  []int
		monthDay  int
		yearMonth int
		yearDay   int
		check     func(TodoTask) bool
	}{
		{RepeatWeekly, []int{5, 1, 1, 2, 3, 4, 6}, 15, 3, 20, func(x TodoTask) bool {
			want := []int{1, 2, 3, 4, 5, 6}
			if len(x.Weekdays) != len(want) {
				return false
			}
			for i := range want {
				if x.Weekdays[i] != want[i] {
					return false
				}
			}
			return x.MonthDay == 0 && x.YearMonth == 0 && x.YearDay == 0
		}},
		{RepeatMonthly, []int{1, 2, 3, 4, 5}, 31, 3, 20, func(x TodoTask) bool {
			return x.MonthDay == 31 && len(x.Weekdays) == 0 && x.YearMonth == 0 && x.YearDay == 0
		}},
		{RepeatYearly, []int{1, 2, 3, 4, 5}, 31, 2, 29, func(x TodoTask) bool {
			return x.YearMonth == 2 && x.YearDay == 29 && len(x.Weekdays) == 0 && x.MonthDay == 0
		}},
		{RepeatDaily, []int{1, 2, 3, 4, 5}, 31, 2, 29, func(x TodoTask) bool {
			return len(x.Weekdays) == 0 && x.MonthDay == 0 && x.YearMonth == 0 && x.YearDay == 0
		}},
	}
	for _, c := range cases {
		tk := base
		tk.Repeat, tk.Weekdays, tk.MonthDay, tk.YearMonth, tk.YearDay = c.repeat, c.weekdays, c.monthDay, c.yearMonth, c.yearDay
		if err := normalizeTodoTask(&tk); err != nil {
			t.Fatalf("%s：规整失败 %v", c.repeat, err)
		}
		if len(tk.Completions) != 1 || tk.Completions[0].DoneNote != "历史" {
			t.Fatalf("%s：切换频率不应丢完成记录 %+v", c.repeat, tk.Completions)
		}
		if !c.check(tk) {
			t.Fatalf("%s：未清理其它频率参数 %+v", c.repeat, tk)
		}
	}
	// 切到每月 31 号后，命中按新频率：2 月落月末
	monthly := base
	monthly.Repeat, monthly.MonthDay = RepeatMonthly, 31
	if err := normalizeTodoTask(&monthly); err != nil {
		t.Fatal(err)
	}
	from, _ := parseStrictDate("2026-01-01")
	to, _ := parseStrictDate("2026-06-30")
	want := []string{"2026-01-31", "2026-02-28", "2026-03-31", "2026-04-30", "2026-05-31", "2026-06-30"}
	got := periodicOccurrences(monthly, from, to)
	if len(got) != len(want) {
		t.Fatalf("切换后命中数不符：want=%v got=%v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("切换后命中[%d]不符：want=%s got=%s", i, want[i], got[i])
		}
	}
}
