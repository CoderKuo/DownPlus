package automation

import (
	"errors"
	"slices"
	"time"

	"downplus/internal/task"
)

type Schedule struct {
	Enabled    bool   `json:"enabled"`
	Weekdays   []int  `json:"weekdays"` // Sunday = 0. Days refer to the start, not the end.
	Start      string `json:"start"`
	End        string `json:"end"`
	SpeedLimit int64  `json:"speedLimit"`
}

func (s *Schedule) normalize() error {
	if len(s.Weekdays) == 0 || len(s.Weekdays) > 7 {
		return errors.New("请为限速时段选择星期")
	}
	s.Weekdays = slices.Clone(s.Weekdays)
	for i, day := range s.Weekdays {
		if day < 0 || day > 6 || slices.Contains(s.Weekdays[:i], day) {
			return errors.New("限速时段的星期无效或重复")
		}
	}
	for _, value := range []string{s.Start, s.End} {
		if _, err := time.Parse("15:04", value); err != nil || len(value) != 5 {
			return errors.New("请使用 24 小时制的 HH:MM 时间")
		}
	}
	if s.Start == s.End {
		return errors.New("开始和结束时间不能相同")
	}
	if !task.ValidSpeedLimit(s.SpeedLimit) {
		return task.ErrInvalidSpeedLimit
	}
	return nil
}

// ActiveSchedule returns the first matching [start, end) interval or -1. Use
// wall-clock weekdays (not now-24h), including on clock changes and resume.
func (c Config) ActiveSchedule(now time.Time) int {
	day, clock := int(now.Weekday()), now.Format("15:04")
	for i, s := range c.Schedules {
		if !s.Enabled {
			continue
		}
		startDay := day
		if s.Start < s.End {
			if clock < s.Start || clock >= s.End {
				continue
			}
		} else if clock < s.End {
			startDay = (day + 6) % 7
		} else if clock < s.Start {
			continue
		}
		if slices.Contains(s.Weekdays, startDay) {
			return i
		}
	}
	return -1
}
